package web

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

type reviewSubscriptionsListOutput struct {
	AppID         string                       `json:"appId"`
	AttachedCount int                          `json:"attachedCount"`
	Subscriptions []webcore.ReviewSubscription `json:"subscriptions"`
}

type reviewSubscriptionMutationOutput struct {
	AppID        string                     `json:"appId"`
	Operation    string                     `json:"operation"`
	Changed      bool                       `json:"changed"`
	SubmissionID string                     `json:"submissionId,omitempty"`
	Subscription webcore.ReviewSubscription `json:"subscription"`
}

type reviewSubscriptionMutationSkip struct {
	Subscription webcore.ReviewSubscription `json:"subscription"`
	Reason       string                     `json:"reason"`
}

type reviewSubscriptionGroupMutationOutput struct {
	AppID              string                           `json:"appId"`
	GroupID            string                           `json:"groupId"`
	GroupReferenceName string                           `json:"groupReferenceName,omitempty"`
	Operation          string                           `json:"operation"`
	ChangedCount       int                              `json:"changedCount"`
	SkippedCount       int                              `json:"skippedCount"`
	Changed            []webcore.ReviewSubscription     `json:"changedSubscriptions,omitempty"`
	Skipped            []reviewSubscriptionMutationSkip `json:"skippedSubscriptions,omitempty"`
}

func reviewSubscriptionName(subscription webcore.ReviewSubscription) string {
	switch {
	case strings.TrimSpace(subscription.Name) != "":
		return strings.TrimSpace(subscription.Name)
	case strings.TrimSpace(subscription.ProductID) != "":
		return strings.TrimSpace(subscription.ProductID)
	default:
		return strings.TrimSpace(subscription.ID)
	}
}

func reviewSubscriptionBool(value bool) string {
	return strconv.FormatBool(value)
}

func reviewSubscriptionAttachmentValue(subscription webcore.ReviewSubscription) string {
	if !subscription.SubmitWithNextAppStoreVersionKnown {
		return "unknown"
	}
	return reviewSubscriptionBool(subscription.SubmitWithNextAppStoreVersion)
}

func reviewSubscriptionState(subscription webcore.ReviewSubscription) string {
	return strings.ToUpper(strings.TrimSpace(subscription.State))
}

// A response without submitWithNextAppStoreVersion is an upstream failure, not
// an operator mistake. Nothing prints this error first, so it must not be a
// ReportedError or the command exits silently.
func reviewSubscriptionUnknownAttachmentError(operation, appID, subscriptionID string) error {
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(fmt.Errorf(
			"web review subscriptions %s: App Store Connect did not return the next-version attachment state for subscription %q; check it with `asc web review subscriptions list --app \"%s\"`, then retry",
			operation,
			strings.TrimSpace(subscriptionID),
			appID,
		), "Check the current attachment with asc web review subscriptions list --app APP_ID before retrying."),
		shared.DiagnosticDependencyFailed,
		"",
	)
}

func reviewSubscriptionAttachPreflight(d *shared.Deps, appID string, subscription webcore.ReviewSubscription) error {
	if !subscription.SubmitWithNextAppStoreVersionKnown {
		return reviewSubscriptionUnknownAttachmentError("attach", appID, subscription.ID)
	}
	state := reviewSubscriptionState(subscription)
	if state == "READY_TO_SUBMIT" {
		return nil
	}

	subscriptionID := strings.TrimSpace(subscription.ID)
	if subscriptionID == "" {
		subscriptionID = "SUB_ID"
	}

	fmt.Fprintln(d.IO.ErrOut, "")
	fmt.Fprintf(
		d.IO.ErrOut,
		"Attach preflight: subscription %q (%s) is %s, so Apple will not attach it to the next app version review yet.\n",
		reviewSubscriptionName(subscription),
		valueOrNA(subscriptionID),
		state,
	)
	fmt.Fprintf(
		d.IO.ErrOut,
		"Hint: run `asc validate subscriptions --app \"%s\"` to inspect readiness.\n",
		valueOrNA(appID),
	)
	fmt.Fprintln(d.IO.ErrOut, "Hint: Apple only allows this attach flow after the subscription reaches READY_TO_SUBMIT.")
	recovery := reviewSubscriptionReadinessRecovery
	switch state {
	case "MISSING_METADATA":
		recovery = "Compare the API state with asc subscriptions view --id SUBSCRIPTION_ID. " + reviewSubscriptionMetadataRecovery
		printReviewSubscriptionMissingMetadataHints(d, fmt.Sprintf("`asc subscriptions view --id %q`", subscriptionID))
		fmt.Fprintf(
			d.IO.ErrOut,
			"Hint: If it is READY_TO_SUBMIT there, nothing is missing; add its version to the app's review submission instead: `asc subscriptions versions list --subscription-id %q`, then find the intended draft with `asc review submissions-list --app %q --state READY_FOR_REVIEW --paginate` and run %s.\n",
			subscriptionID,
			appID,
			reviewSubscriptionVersionItemCommand,
		)
	case "":
		recovery = "Check the current readiness with asc web review subscriptions list --app APP_ID before retrying."
		fmt.Fprintln(d.IO.ErrOut, "Hint: Refresh App Store Connect or rerun `asc web review subscriptions list` to confirm the current readiness state before retrying.")
	default:
		fmt.Fprintln(d.IO.ErrOut, "Hint: Complete the outstanding App Store Connect action for this subscription, then retry once it reaches READY_TO_SUBMIT.")
	}

	return shared.WithJSONRecoveryHint(shared.NewNotConfiguredReportedError(
		fmt.Errorf(
			"web review subscriptions attach: subscription %q is %s; Apple only allows attach once it reaches READY_TO_SUBMIT",
			subscriptionID,
			state,
		),
	), recovery)
}

// reviewSubscriptionBrokerRefusalError explains a broker's 403 refusal of
// POST /iris/v1/subscriptionSubmissions. The broker decides what a lent session
// may send, so asc sends the request and reports the broker's own answer
// rather than assuming its policy. The refusal is the broker's, not the
// account's permissions, and the App Store Connect API path still works.
// It returns nil for any other error, including a broker's rate limit or
// outage, which a retry can fix. attached lists subscriptions an earlier
// request in the same run attached.
func reviewSubscriptionBrokerRefusalError(operation string, err error, notAttached, attached []string) error {
	refusal, ok := errors.AsType[*webcore.BrokerError](err)
	if !ok || refusal.Status != http.StatusForbidden {
		return nil
	}
	subscriptionID := "SUB_ID"
	each := ""
	if len(notAttached) == 1 && strings.TrimSpace(notAttached[0]) != "" {
		subscriptionID = strings.TrimSpace(notAttached[0])
	} else {
		each = " for each subscription"
	}
	outcome := "nothing was attached"
	recovery := "Verify the intended subscriptions. Use --review-items with an authorized App Store Connect API key or attach in App Store Connect."
	if len(attached) > 0 {
		recovery = "Some subscriptions were attached. Inspect the current attachment with asc web review subscriptions list --app APP_ID. Use --review-items with an authorized App Store Connect API key only for remaining subscriptions."
		outcome = fmt.Sprintf("%s attached before the refusal; %s did not", shared.SanitizeTerminal(strings.Join(attached, ", ")), shared.SanitizeTerminal(strings.Join(notAttached, ", ")))
	}
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(&shared.HintedError{
			Err: fmt.Errorf(
				"web review subscriptions %s: this Apple session can't submit subscriptions for review: the web session broker lending it refused POST /iris/v1/subscriptionSubmissions, so %s: %w",
				operation,
				outcome,
				refusal,
			),
			Hint: fmt.Sprintf(
				"Rerun with --review-items to add the subscription to the app's review submission with the App Store Connect API key instead%s, or do it by hand: `asc subscriptions versions list --subscription-id %q`, then `asc review items add --submission \"SUBMISSION_ID\" --item-type subscriptionVersions --item-id \"VERSION_ID\"`. Or attach it in App Store Connect (App Store > Subscriptions), or ask the user to.",
				each,
				subscriptionID,
			),
		}, recovery),
		shared.DiagnosticDependencyFailed,
		"",
	)
}

const (
	reviewSubscriptionReadinessRecovery = "Check readiness with asc validate subscriptions --app APP_ID and address the outstanding requirements before retrying."
	reviewSubscriptionMetadataRecovery  = "If the API reports READY_TO_SUBMIT, list the versions with asc subscriptions versions list --subscription-id SUBSCRIPTION_ID. Find the intended draft with asc review submissions-list --app APP_ID --state READY_FOR_REVIEW --paginate. Verify it and add the eligible version with asc review items add --submission SUBMISSION_ID --item-type subscriptionVersions --item-id VERSION_ID."
)

const reviewSubscriptionVersionItemCommand = "`asc review items add --submission \"SUBMISSION_ID\" --item-type subscriptionVersions --item-id \"VERSION_ID\"`"

// printReviewSubscriptionMissingMetadataHints explains a MISSING_METADATA
// state from the web review listing. The listing names no missing field, and
// it can keep reporting MISSING_METADATA for a subscription the App Store
// Connect API reports READY_TO_SUBMIT, so waiting does not change it.
func printReviewSubscriptionMissingMetadataHints(d *shared.Deps, apiStateCommand string) {
	fmt.Fprintln(d.IO.ErrOut, "Hint: Apple's web review listing does not say which metadata is missing, and its state does not change by waiting; retrying won't help until the subscription's metadata or review path changes.")
	fmt.Fprintf(d.IO.ErrOut, "Hint: Compare the App Store Connect API state with %s.\n", apiStateCommand)
}

func countAttachedReviewSubscriptions(subscriptions []webcore.ReviewSubscription) int {
	count := 0
	for _, subscription := range subscriptions {
		if subscription.SubmitWithNextAppStoreVersionKnown && subscription.SubmitWithNextAppStoreVersion {
			count++
		}
	}
	return count
}

func buildReviewSubscriptionGroupMutationRows(payload reviewSubscriptionGroupMutationOutput) [][]string {
	rows := [][]string{
		{"Summary", "App ID", valueOrNA(payload.AppID)},
		{"Summary", "Group ID", valueOrNA(payload.GroupID)},
		{"Summary", "Group", valueOrNA(payload.GroupReferenceName)},
		{"Summary", "Operation", valueOrNA(payload.Operation)},
		{"Summary", "Changed Count", strconv.Itoa(payload.ChangedCount)},
		{"Summary", "Skipped Count", strconv.Itoa(payload.SkippedCount)},
	}
	for i, subscription := range payload.Changed {
		rows = append(rows, []string{
			"Changed",
			fmt.Sprintf("Subscription %d", i+1),
			fmt.Sprintf(
				"id=%s name=%s state=%s attached=%s",
				valueOrNA(subscription.ID),
				valueOrNA(reviewSubscriptionName(subscription)),
				valueOrNA(subscription.State),
				reviewSubscriptionBool(subscription.SubmitWithNextAppStoreVersion),
			),
		})
	}
	for i, skipped := range payload.Skipped {
		rows = append(rows, []string{
			"Skipped",
			fmt.Sprintf("Subscription %d", i+1),
			fmt.Sprintf(
				"id=%s name=%s reason=%s",
				valueOrNA(skipped.Subscription.ID),
				valueOrNA(reviewSubscriptionName(skipped.Subscription)),
				valueOrNA(skipped.Reason),
			),
		})
	}
	return rows
}

func renderReviewSubscriptionGroupMutationTable(d *shared.Deps, payload reviewSubscriptionGroupMutationOutput) error {
	headers := []string{"Section", "Field", "Value"}
	asc.RenderTableTo(d.IO.Out, headers, buildReviewSubscriptionGroupMutationRows(payload))
	return nil
}

func renderReviewSubscriptionGroupMutationMarkdown(d *shared.Deps, payload reviewSubscriptionGroupMutationOutput) error {
	headers := []string{"Section", "Field", "Value"}
	asc.RenderMarkdownTo(d.IO.Out, headers, buildReviewSubscriptionGroupMutationRows(payload))
	return nil
}

func buildReviewSubscriptionsListTableRows(subscriptions []webcore.ReviewSubscription) [][]string {
	rows := make([][]string, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		rows = append(rows, []string{
			valueOrNA(subscription.GroupID),
			valueOrNA(subscription.GroupReferenceName),
			valueOrNA(subscription.ID),
			valueOrNA(subscription.ProductID),
			valueOrNA(reviewSubscriptionName(subscription)),
			valueOrNA(subscription.State),
			reviewSubscriptionAttachmentValue(subscription),
			reviewSubscriptionBool(subscription.IsAppStoreReviewInProgress),
		})
	}
	return rows
}

func renderReviewSubscriptionsListTable(d *shared.Deps, payload reviewSubscriptionsListOutput) error {
	headers := []string{"Group ID", "Group", "Subscription ID", "Product ID", "Name", "State", "Next Version", "Review In Progress"}
	asc.RenderTableTo(d.IO.Out, headers, buildReviewSubscriptionsListTableRows(payload.Subscriptions))
	return nil
}

func renderReviewSubscriptionsListMarkdown(d *shared.Deps, payload reviewSubscriptionsListOutput) error {
	headers := []string{"Group ID", "Group", "Subscription ID", "Product ID", "Name", "State", "Next Version", "Review In Progress"}
	asc.RenderMarkdownTo(d.IO.Out, headers, buildReviewSubscriptionsListTableRows(payload.Subscriptions))
	return nil
}

func buildReviewSubscriptionMutationRows(payload reviewSubscriptionMutationOutput) [][]string {
	return [][]string{
		{"Mutation", "App ID", valueOrNA(payload.AppID)},
		{"Mutation", "Operation", valueOrNA(payload.Operation)},
		{"Mutation", "Changed", reviewSubscriptionBool(payload.Changed)},
		{"Mutation", "Submission ID", valueOrNA(payload.SubmissionID)},
		{"Subscription", "Subscription ID", valueOrNA(payload.Subscription.ID)},
		{"Subscription", "Product ID", valueOrNA(payload.Subscription.ProductID)},
		{"Subscription", "Name", valueOrNA(reviewSubscriptionName(payload.Subscription))},
		{"Subscription", "Group", valueOrNA(payload.Subscription.GroupReferenceName)},
		{"Subscription", "State", valueOrNA(payload.Subscription.State)},
		{"Subscription", "Next Version", reviewSubscriptionAttachmentValue(payload.Subscription)},
		{"Subscription", "Review In Progress", reviewSubscriptionBool(payload.Subscription.IsAppStoreReviewInProgress)},
	}
}

func renderReviewSubscriptionMutationTable(d *shared.Deps, payload reviewSubscriptionMutationOutput) error {
	headers := []string{"Section", "Field", "Value"}
	asc.RenderTableTo(d.IO.Out, headers, buildReviewSubscriptionMutationRows(payload))
	return nil
}

func renderReviewSubscriptionMutationMarkdown(d *shared.Deps, payload reviewSubscriptionMutationOutput) error {
	headers := []string{"Section", "Field", "Value"}
	asc.RenderMarkdownTo(d.IO.Out, headers, buildReviewSubscriptionMutationRows(payload))
	return nil
}

func findReviewSubscription(subscriptions []webcore.ReviewSubscription, selector string) (*webcore.ReviewSubscription, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return nil, fmt.Errorf("subscription selector is required")
	}

	var idMatches []webcore.ReviewSubscription
	for _, subscription := range subscriptions {
		if strings.TrimSpace(subscription.ID) == selector {
			idMatches = append(idMatches, subscription)
		}
	}
	switch len(idMatches) {
	case 1:
		match := idMatches[0]
		return &match, nil
	case 0:
	default:
		candidates := make([]shared.ExactSelectorCandidate, 0, len(idMatches))
		for _, match := range idMatches {
			candidates = append(candidates, shared.ExactSelectorCandidate{
				ID:        strings.TrimSpace(match.ID),
				ProductID: strings.TrimSpace(match.ProductID),
				Name:      strings.TrimSpace(match.Name),
			})
		}
		return nil, &shared.AmbiguousSelectionError{
			Kind:             "subscription",
			Description:      fmt.Sprintf("%q by id", selector),
			Flag:             "--subscription-id",
			Candidates:       shared.ExactSelectorAmbiguousCandidates(candidates),
			DisplayTextLimit: shared.AmbiguousDiagnosticTextLimit,
		}
	}

	candidates := make([]shared.ExactSelectorCandidate, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		candidates = append(candidates, shared.ExactSelectorCandidate{
			ID:        strings.TrimSpace(subscription.ID),
			ProductID: strings.TrimSpace(subscription.ProductID),
			Name:      strings.TrimSpace(subscription.Name),
		})
	}

	candidate, err := shared.ResolveExactSelectorCandidate(selector, "subscription", candidates)
	if err != nil {
		return nil, err
	}

	for i := range subscriptions {
		if strings.TrimSpace(subscriptions[i].ID) == strings.TrimSpace(candidate.ID) {
			match := subscriptions[i]
			return &match, nil
		}
	}
	return nil, fmt.Errorf("subscription %q resolved to %q but was not present in review results", selector, candidate.ID)
}

func findReviewSubscriptionsByGroup(subscriptions []webcore.ReviewSubscription, groupID string) []webcore.ReviewSubscription {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return nil
	}
	filtered := make([]webcore.ReviewSubscription, 0)
	for _, subscription := range subscriptions {
		if strings.TrimSpace(subscription.GroupID) == groupID {
			filtered = append(filtered, subscription)
		}
	}
	return filtered
}

// findReviewSubscriptionGroup resolves one group from the app-scoped review
// listing. The listing contains one row per subscription, so group IDs must be
// deduplicated before a human-readable group-name lookup can be considered
// unambiguous.
func findReviewSubscriptionGroup(subscriptions []webcore.ReviewSubscription, selector string) (*webcore.ReviewSubscription, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return nil, fmt.Errorf("subscription group selector is required")
	}

	groups := make([]webcore.ReviewSubscription, 0)
	groupIndexes := make(map[string]int)
	for _, subscription := range subscriptions {
		groupID := strings.TrimSpace(subscription.GroupID)
		if groupID == "" {
			continue
		}
		if index, ok := groupIndexes[groupID]; ok {
			// Prefer the row that contains a label if the included resource was
			// incomplete on an earlier subscription row.
			if strings.TrimSpace(groups[index].GroupReferenceName) == "" && strings.TrimSpace(subscription.GroupReferenceName) != "" {
				groups[index].GroupReferenceName = strings.TrimSpace(subscription.GroupReferenceName)
			}
			continue
		}
		groupIndexes[groupID] = len(groups)
		groups = append(groups, webcore.ReviewSubscription{
			GroupID:            groupID,
			GroupReferenceName: strings.TrimSpace(subscription.GroupReferenceName),
		})
	}

	for _, group := range groups {
		if strings.TrimSpace(group.GroupID) == selector {
			match := group
			return &match, nil
		}
	}

	candidates := make([]shared.ExactSelectorCandidate, 0, len(groups))
	for _, group := range groups {
		candidates = append(candidates, shared.ExactSelectorCandidate{
			ID:   strings.TrimSpace(group.GroupID),
			Name: strings.TrimSpace(group.GroupReferenceName),
		})
	}
	candidate, err := shared.ResolveExactSelectorCandidate(selector, "subscription group", candidates)
	if err != nil {
		return nil, err
	}
	for _, group := range groups {
		if strings.TrimSpace(group.GroupID) == strings.TrimSpace(candidate.ID) {
			match := group
			return &match, nil
		}
	}
	return nil, fmt.Errorf("subscription group %q resolved to %q but was not present in review results", selector, candidate.ID)
}

func withReviewSelectorDiagnostic(err error, parameter string) error {
	if err == nil {
		return nil
	}
	// Lookup failures caused by an HTTP response, transport, or context must
	// retain their existing classification. Only local selector-resolution
	// failures are validation diagnostics.
	lower := strings.ToLower(err.Error())
	if !shared.IsAmbiguousSelection(err) &&
		!strings.Contains(lower, "selector") &&
		!strings.Contains(lower, "not found") &&
		!strings.Contains(lower, " matches ") &&
		!strings.Contains(lower, "unexpected resource type") {
		return err
	}
	code := shared.DiagnosticInvalidInput
	if strings.Contains(lower, "not found") {
		code = shared.DiagnosticResourceNotFound
	}
	return shared.WithDiagnostic(shared.NewValidationError(err), code, parameter)
}

func reviewSubscriptionGroupLabel(subscriptions []webcore.ReviewSubscription, groupID string) string {
	for _, subscription := range subscriptions {
		if strings.TrimSpace(subscription.GroupReferenceName) != "" {
			return strings.TrimSpace(subscription.GroupReferenceName)
		}
	}
	return strings.TrimSpace(groupID)
}

func reviewSubscriptionAttachSkipReason(subscription webcore.ReviewSubscription) string {
	switch state := reviewSubscriptionState(subscription); state {
	case "MISSING_METADATA":
		return "state is MISSING_METADATA; run `asc validate subscriptions` and upload missing assets first"
	case "READY_TO_SUBMIT":
		return "state is READY_TO_SUBMIT but the refreshed review state still shows not attached"
	case "":
		return "state is unknown; Apple only allows attach from READY_TO_SUBMIT"
	default:
		return fmt.Sprintf("state is %s; Apple only allows attach from READY_TO_SUBMIT", state)
	}
}

func reviewSubscriptionAttachUnchangedAfterRefreshReason() string {
	return "attach request completed but refreshed state still shows not attached"
}

func reviewSubscriptionRemoveUnchangedAfterRefreshReason() string {
	return "remove request completed but refreshed state still shows attached"
}

func reviewSubscriptionChangedAfterRefresh(subscription webcore.ReviewSubscription, wantAttached bool) bool {
	return subscription.SubmitWithNextAppStoreVersionKnown && subscription.SubmitWithNextAppStoreVersion == wantAttached
}

func collectReviewSubscriptionGroupChanges(
	refreshedGroup []webcore.ReviewSubscription,
	subscriptionIDs []string,
	wantAttached bool,
	unchangedReason string,
) ([]webcore.ReviewSubscription, []reviewSubscriptionMutationSkip) {
	changed := make([]webcore.ReviewSubscription, 0, len(subscriptionIDs))
	skipped := make([]reviewSubscriptionMutationSkip, 0)
	for _, subscriptionID := range subscriptionIDs {
		refreshed, err := findReviewSubscription(refreshedGroup, subscriptionID)
		if err != nil {
			skipped = append(skipped, reviewSubscriptionMutationSkip{
				Subscription: webcore.ReviewSubscription{ID: strings.TrimSpace(subscriptionID)},
				Reason:       "subscription was not found after refresh",
			})
			continue
		}
		if !refreshed.SubmitWithNextAppStoreVersionKnown {
			skipped = append(skipped, reviewSubscriptionMutationSkip{
				Subscription: *refreshed,
				Reason:       "next-version attachment state is unknown after refresh",
			})
			continue
		}
		if reviewSubscriptionChangedAfterRefresh(*refreshed, wantAttached) {
			changed = append(changed, *refreshed)
			continue
		}
		skipped = append(skipped, reviewSubscriptionMutationSkip{
			Subscription: *refreshed,
			Reason:       unchangedReason,
		})
	}
	return changed, skipped
}

func reviewSubscriptionGroupAttachPreflight(d *shared.Deps, appID, groupID string, subscriptions []webcore.ReviewSubscription) error {
	readyCount := 0
	attachedCount := 0
	for _, subscription := range subscriptions {
		if subscription.SubmitWithNextAppStoreVersionKnown && subscription.SubmitWithNextAppStoreVersion {
			attachedCount++
		}
		if reviewSubscriptionState(subscription) == "READY_TO_SUBMIT" && subscription.SubmitWithNextAppStoreVersionKnown && !subscription.SubmitWithNextAppStoreVersion {
			readyCount++
		}
	}
	if readyCount > 0 || attachedCount > 0 {
		return nil
	}

	fmt.Fprintln(d.IO.ErrOut, "")
	fmt.Fprintf(
		d.IO.ErrOut,
		"Attach preflight: subscription group %q (%s) has no READY_TO_SUBMIT subscriptions for first-submission attachment yet.\n",
		reviewSubscriptionGroupLabel(subscriptions, groupID),
		valueOrNA(groupID),
	)
	fmt.Fprintf(
		d.IO.ErrOut,
		"Hint: run `asc validate subscriptions --app \"%s\"` to inspect readiness.\n",
		valueOrNA(appID),
	)
	fmt.Fprintln(d.IO.ErrOut, "Hint: Apple only allows attach after the relevant subscriptions reach READY_TO_SUBMIT.")
	missingMetadata := false
	for _, subscription := range subscriptions {
		if reviewSubscriptionState(subscription) == "MISSING_METADATA" {
			missingMetadata = true
			break
		}
	}
	recovery := reviewSubscriptionReadinessRecovery
	if missingMetadata {
		recovery = "Compare the API state with asc subscriptions list --group-id GROUP_ID. " + reviewSubscriptionMetadataRecovery
		printReviewSubscriptionMissingMetadataHints(d, fmt.Sprintf("`asc subscriptions list --group-id %q`", strings.TrimSpace(groupID)))
		fmt.Fprintf(
			d.IO.ErrOut,
			"Hint: Subscriptions it reports READY_TO_SUBMIT are complete; add each one's version to the app's review submission instead: `asc subscriptions versions list --subscription-id \"SUB_ID\"`, then find the intended draft with `asc review submissions-list --app %q --state READY_FOR_REVIEW --paginate` and run %s.\n",
			appID,
			reviewSubscriptionVersionItemCommand,
		)
	}

	return shared.WithJSONRecoveryHint(shared.NewNotConfiguredReportedError(
		fmt.Errorf(
			"web review subscriptions attach-group: group %q has no READY_TO_SUBMIT subscriptions to attach",
			groupID,
		),
	), recovery)
}

func loadReviewSubscriptionsWithLabelWith(ctx context.Context, d *shared.Deps, client *webcore.Client, appID, label string) ([]webcore.ReviewSubscription, error) {
	return withWebSpinnerValueWith(d, label, func() ([]webcore.ReviewSubscription, error) {
		return client.ListReviewSubscriptions(ctx, appID)
	})
}

// newWebReviewSubscriptionsCommand returns the app-version subscription attach helpers.
func newWebReviewSubscriptionsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web review subscriptions", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "subscriptions",
		ShortUsage: "asc web review subscriptions <subcommand> [flags]",
		ShortHelp:  "Inspect and mutate review-attached subscriptions.",
		LongHelp: `WEB SESSION WORKFLOWS

Inspect and mutate subscription selection for the next app version review.

Subcommands:
  list    List subscriptions and their next-version attach state
  attach  Attach one subscription to the next app version review
  attach-group  Attach all READY_TO_SUBMIT subscriptions in one group
  remove  Remove one subscription from the next app version review
  remove-group  Remove all attached subscriptions in one group

`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newWebReviewSubscriptionsListCommand(d),
			newWebReviewSubscriptionsAttachCommand(d),
			newWebReviewSubscriptionsAttachGroupCommand(d),
			newWebReviewSubscriptionsRemoveCommand(d),
			newWebReviewSubscriptionsRemoveGroupCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// newWebReviewSubscriptionsListCommand lists review-scoped subscriptions for an app.
func newWebReviewSubscriptionsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web review subscriptions list", flag.ExitOnError)

	appID := fs.String("app", "", "App ID (or ASC_APP_ID env)")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc web review subscriptions list [--app APP_ID] [flags]",
		ShortHelp:  "List subscriptions and next-version attach state.",
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedAppID := strings.TrimSpace(d.ResolveAppID(*appID))
			if trimmedAppID == "" {
				return shared.WithDiagnostic(
					d.UsageError("--app is required (or set ASC_APP_ID)"),
					shared.DiagnosticRequiredInputMissing,
					"--app",
				)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			client := newWebClientFn(session)

			subscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Loading review subscriptions")
			if err != nil {
				return withWebAuthHint(err, "web review subscriptions list")
			}

			payload := reviewSubscriptionsListOutput{
				AppID:         trimmedAppID,
				AttachedCount: countAttachedReviewSubscriptions(subscriptions),
				Subscriptions: subscriptions,
			}
			return d.PrintOutputWithRenderers(
				payload,
				*output.Output,
				*output.Pretty,
				func() error { return renderReviewSubscriptionsListTable(d, payload) },
				func() error { return renderReviewSubscriptionsListMarkdown(d, payload) },
			)
		},
	}
}

// newWebReviewSubscriptionsAttachCommand attaches a subscription to the next app version review.
func newWebReviewSubscriptionsAttachCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web review subscriptions attach", flag.ExitOnError)

	appID := fs.String("app", "", "App ID (or ASC_APP_ID env)")
	subscriptionID := fs.String("subscription-id", "", "Subscription ID, product ID, or exact current name")
	confirm := fs.Bool("confirm", false, "Confirm the attach operation")
	attachFlags := bindReviewSubscriptionAttachFlags(fs)
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "attach",
		ShortUsage: "asc web review subscriptions attach --app APP_ID --subscription-id SUB_ID --confirm [flags]",
		ShortHelp:  "Attach a subscription to the next app version review.",
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedAppID := strings.TrimSpace(d.ResolveAppID(*appID))
			trimmedSubscriptionID := strings.TrimSpace(*subscriptionID)
			switch {
			case trimmedAppID == "":
				return d.UsageError("--app is required (or set ASC_APP_ID)")
			case trimmedSubscriptionID == "":
				return d.UsageError("--subscription-id is required")
			case !*confirm:
				return d.RequireConfirm(*confirm)
			}

			if *attachFlags.reviewItems {
				draftFlags, err := validateReviewSubscriptionAttachDraftFlags(d, fs, attachFlags)
				if err != nil {
					return err
				}
				return runReviewSubscriptionAttachWithReviewItems(ctx, d, reviewSubscriptionAttachRequest{
					AppID: trimmedAppID, SubscriptionID: trimmedSubscriptionID, Draft: draftFlags, Output: *output.Output, Pretty: *output.Pretty,
				})
			}
			if err := prepareWebSubscriptionAttach(d, fs); err != nil {
				return err
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			client := newWebClientFn(session)

			subscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Loading review subscriptions")
			if err != nil {
				return withWebAuthHint(err, "web review subscriptions attach")
			}
			selected, err := findReviewSubscription(subscriptions, trimmedSubscriptionID)
			if err != nil {
				return fmt.Errorf("subscription lookup for app %q failed: %w", trimmedAppID, withReviewSelectorDiagnostic(err, "--subscription-id"))
			}
			trimmedSubscriptionID = strings.TrimSpace(selected.ID)

			payload := reviewSubscriptionMutationOutput{
				AppID:        trimmedAppID,
				Operation:    "attach",
				Changed:      false,
				Subscription: *selected,
			}
			if !selected.SubmitWithNextAppStoreVersionKnown {
				return reviewSubscriptionAttachPreflight(d, trimmedAppID, *selected)
			}
			if !selected.SubmitWithNextAppStoreVersion {
				if err := reviewSubscriptionAttachPreflight(d, trimmedAppID, *selected); err != nil {
					return err
				}

				submission, err := withWebSpinnerValueWith(d, "Attaching subscription to next app version", func() (webcore.ReviewSubscriptionSubmission, error) {
					return client.CreateSubscriptionSubmission(requestCtx, trimmedSubscriptionID)
				})
				if err != nil {
					if refusal := reviewSubscriptionBrokerRefusalError("attach", err, []string{trimmedSubscriptionID}, nil); refusal != nil {
						return refusal
					}
					return withWebAuthHint(err, "web review subscriptions attach")
				}

				refreshedSubscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Refreshing review subscriptions")
				if err != nil {
					return reviewSubscriptionProgressError(err, "web review subscriptions attach", 1)
				}
				refreshed, err := findReviewSubscription(refreshedSubscriptions, trimmedSubscriptionID)
				if err != nil {
					failure := fmt.Errorf("subscription %q was not found for app %q after attach: %w", trimmedSubscriptionID, trimmedAppID, err)
					return reviewSubscriptionProgressError(failure, "web review subscriptions attach", 1)
				}
				payload.SubmissionID = strings.TrimSpace(submission.ID)
				payload.Changed = reviewSubscriptionChangedAfterRefresh(*refreshed, true)
				payload.Subscription = *refreshed
			}

			return d.PrintOutputWithRenderers(
				payload,
				*output.Output,
				*output.Pretty,
				func() error { return renderReviewSubscriptionMutationTable(d, payload) },
				func() error { return renderReviewSubscriptionMutationMarkdown(d, payload) },
			)
		},
	}
}

// newWebReviewSubscriptionsAttachGroupCommand attaches every READY_TO_SUBMIT subscription in one group.
func newWebReviewSubscriptionsAttachGroupCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web review subscriptions attach-group", flag.ExitOnError)

	appID := fs.String("app", "", "App ID (or ASC_APP_ID env)")
	groupID := fs.String("group-id", "", "Subscription group ID or exact current name")
	confirm := fs.Bool("confirm", false, "Confirm the attach-group operation")
	attachFlags := bindReviewSubscriptionAttachFlags(fs)
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "attach-group",
		ShortUsage: "asc web review subscriptions attach-group --app APP_ID --group-id GROUP_ID_OR_NAME --confirm [flags]",
		ShortHelp:  "Attach all READY_TO_SUBMIT subscriptions in one group.",
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedAppID := strings.TrimSpace(d.ResolveAppID(*appID))
			trimmedGroupID := strings.TrimSpace(*groupID)
			switch {
			case trimmedAppID == "":
				return d.UsageError("--app is required (or set ASC_APP_ID)")
			case trimmedGroupID == "":
				return d.UsageError("--group-id is required")
			case !*confirm:
				return d.RequireConfirm(*confirm)
			}

			if *attachFlags.reviewItems {
				draftFlags, err := validateReviewSubscriptionAttachDraftFlags(d, fs, attachFlags)
				if err != nil {
					return err
				}
				return runReviewSubscriptionAttachGroupWithReviewItems(ctx, d, reviewSubscriptionAttachRequest{
					AppID: trimmedAppID, GroupID: trimmedGroupID, Draft: draftFlags, Output: *output.Output, Pretty: *output.Pretty,
				})
			}
			if err := prepareWebSubscriptionAttach(d, fs); err != nil {
				return err
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			client := newWebClientFn(session)

			subscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Loading review subscriptions")
			if err != nil {
				return withWebAuthHint(err, "web review subscriptions attach-group")
			}
			selectedGroup, err := findReviewSubscriptionGroup(subscriptions, trimmedGroupID)
			if err != nil {
				return fmt.Errorf("subscription group lookup for app %q failed: %w", trimmedAppID, withReviewSelectorDiagnostic(err, "--group-id"))
			}
			trimmedGroupID = strings.TrimSpace(selectedGroup.GroupID)
			groupSubscriptions := findReviewSubscriptionsByGroup(subscriptions, trimmedGroupID)
			if len(groupSubscriptions) == 0 {
				return fmt.Errorf("subscription group %q was not found for app %q", trimmedGroupID, trimmedAppID)
			}
			if err := reviewSubscriptionGroupAttachPreflight(d, trimmedAppID, trimmedGroupID, groupSubscriptions); err != nil {
				return err
			}

			skipped := make([]reviewSubscriptionMutationSkip, 0)
			attachIDs := make([]string, 0)
			for _, subscription := range groupSubscriptions {
				switch {
				case !subscription.SubmitWithNextAppStoreVersionKnown:
					skipped = append(skipped, reviewSubscriptionMutationSkip{Subscription: subscription, Reason: "next-version attachment state is unknown"})
				case subscription.SubmitWithNextAppStoreVersion:
					skipped = append(skipped, reviewSubscriptionMutationSkip{Subscription: subscription, Reason: "already attached"})
				case reviewSubscriptionState(subscription) != "READY_TO_SUBMIT":
					skipped = append(skipped, reviewSubscriptionMutationSkip{Subscription: subscription, Reason: reviewSubscriptionAttachSkipReason(subscription)})
				default:
					attachIDs = append(attachIDs, strings.TrimSpace(subscription.ID))
				}
			}

			attached := 0
			if len(attachIDs) > 0 {
				err = withWebSpinnerWith(d, "Attaching subscription group to next app version", func() error {
					for _, subscriptionID := range attachIDs {
						if _, err := client.CreateSubscriptionSubmission(requestCtx, subscriptionID); err != nil {
							return err
						}
						attached++
					}
					return nil
				})
				if err != nil {
					if refusal := reviewSubscriptionBrokerRefusalError("attach-group", err, attachIDs[attached:], attachIDs[:attached]); refusal != nil {
						return refusal
					}
					return reviewSubscriptionProgressError(err, "web review subscriptions attach-group", attached)
				}
			}

			refreshedSubscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Refreshing review subscriptions")
			if err != nil {
				return reviewSubscriptionProgressError(err, "web review subscriptions attach-group", attached)
			}
			refreshedGroup := findReviewSubscriptionsByGroup(refreshedSubscriptions, trimmedGroupID)

			changed, postRefreshSkipped := collectReviewSubscriptionGroupChanges(
				refreshedGroup,
				attachIDs,
				true,
				reviewSubscriptionAttachUnchangedAfterRefreshReason(),
			)
			skipped = append(skipped, postRefreshSkipped...)

			payload := reviewSubscriptionGroupMutationOutput{
				AppID:              trimmedAppID,
				GroupID:            trimmedGroupID,
				GroupReferenceName: reviewSubscriptionGroupLabel(refreshedGroup, trimmedGroupID),
				Operation:          "attach-group",
				ChangedCount:       len(changed),
				SkippedCount:       len(skipped),
				Changed:            changed,
				Skipped:            skipped,
			}

			return d.PrintOutputWithRenderers(
				payload,
				*output.Output,
				*output.Pretty,
				func() error { return renderReviewSubscriptionGroupMutationTable(d, payload) },
				func() error { return renderReviewSubscriptionGroupMutationMarkdown(d, payload) },
			)
		},
	}
}

// newWebReviewSubscriptionsRemoveCommand removes a subscription from the next app version review.
func newWebReviewSubscriptionsRemoveCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web review subscriptions remove", flag.ExitOnError)

	appID := fs.String("app", "", "App ID (or ASC_APP_ID env)")
	subscriptionID := fs.String("subscription-id", "", "Subscription ID, product ID, or exact current name")
	confirm := fs.Bool("confirm", false, "Confirm the remove operation")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "remove",
		ShortUsage: "asc web review subscriptions remove --app APP_ID --subscription-id SUB_ID --confirm [flags]",
		ShortHelp:  "Remove a subscription from the next app version review.",
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedAppID := strings.TrimSpace(d.ResolveAppID(*appID))
			trimmedSubscriptionID := strings.TrimSpace(*subscriptionID)
			switch {
			case trimmedAppID == "":
				return d.UsageError("--app is required (or set ASC_APP_ID)")
			case trimmedSubscriptionID == "":
				return d.UsageError("--subscription-id is required")
			case !*confirm:
				return d.RequireConfirm(*confirm)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			client := newWebClientFn(session)

			subscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Loading review subscriptions")
			if err != nil {
				return withWebAuthHint(err, "web review subscriptions remove")
			}
			selected, err := findReviewSubscription(subscriptions, trimmedSubscriptionID)
			if err != nil {
				return fmt.Errorf("subscription lookup for app %q failed: %w", trimmedAppID, withReviewSelectorDiagnostic(err, "--subscription-id"))
			}
			trimmedSubscriptionID = strings.TrimSpace(selected.ID)

			payload := reviewSubscriptionMutationOutput{
				AppID:        trimmedAppID,
				Operation:    "remove",
				Changed:      false,
				Subscription: *selected,
			}
			if !selected.SubmitWithNextAppStoreVersionKnown {
				return reviewSubscriptionUnknownAttachmentError("remove", trimmedAppID, trimmedSubscriptionID)
			}
			if selected.SubmitWithNextAppStoreVersion {
				err = withWebSpinnerWith(d, "Removing subscription from next app version", func() error {
					return client.DeleteSubscriptionSubmission(requestCtx, trimmedSubscriptionID)
				})
				if err != nil {
					return withWebAuthHint(err, "web review subscriptions remove")
				}

				refreshedSubscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Refreshing review subscriptions")
				if err != nil {
					return reviewSubscriptionProgressError(err, "web review subscriptions remove", 1)
				}
				refreshed, err := findReviewSubscription(refreshedSubscriptions, trimmedSubscriptionID)
				if err != nil {
					failure := fmt.Errorf("subscription %q was not found for app %q after remove: %w", trimmedSubscriptionID, trimmedAppID, err)
					return reviewSubscriptionProgressError(failure, "web review subscriptions remove", 1)
				}
				payload.Changed = reviewSubscriptionChangedAfterRefresh(*refreshed, false)
				payload.Subscription = *refreshed
			}

			return d.PrintOutputWithRenderers(
				payload,
				*output.Output,
				*output.Pretty,
				func() error { return renderReviewSubscriptionMutationTable(d, payload) },
				func() error { return renderReviewSubscriptionMutationMarkdown(d, payload) },
			)
		},
	}
}

// newWebReviewSubscriptionsRemoveGroupCommand removes all attached subscriptions in one group.
func newWebReviewSubscriptionsRemoveGroupCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web review subscriptions remove-group", flag.ExitOnError)

	appID := fs.String("app", "", "App ID (or ASC_APP_ID env)")
	groupID := fs.String("group-id", "", "Subscription group ID or exact current name")
	confirm := fs.Bool("confirm", false, "Confirm the remove-group operation")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "remove-group",
		ShortUsage: "asc web review subscriptions remove-group --app APP_ID --group-id GROUP_ID_OR_NAME --confirm [flags]",
		ShortHelp:  "Remove all attached subscriptions in one group.",
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedAppID := strings.TrimSpace(d.ResolveAppID(*appID))
			trimmedGroupID := strings.TrimSpace(*groupID)
			switch {
			case trimmedAppID == "":
				return d.UsageError("--app is required (or set ASC_APP_ID)")
			case trimmedGroupID == "":
				return d.UsageError("--group-id is required")
			case !*confirm:
				return d.RequireConfirm(*confirm)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return err
			}
			client := newWebClientFn(session)

			subscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Loading review subscriptions")
			if err != nil {
				return withWebAuthHint(err, "web review subscriptions remove-group")
			}
			selectedGroup, err := findReviewSubscriptionGroup(subscriptions, trimmedGroupID)
			if err != nil {
				return fmt.Errorf("subscription group lookup for app %q failed: %w", trimmedAppID, withReviewSelectorDiagnostic(err, "--group-id"))
			}
			trimmedGroupID = strings.TrimSpace(selectedGroup.GroupID)
			groupSubscriptions := findReviewSubscriptionsByGroup(subscriptions, trimmedGroupID)
			if len(groupSubscriptions) == 0 {
				return fmt.Errorf("subscription group %q was not found for app %q", trimmedGroupID, trimmedAppID)
			}

			skipped := make([]reviewSubscriptionMutationSkip, 0)
			removeIDs := make([]string, 0)
			for _, subscription := range groupSubscriptions {
				if !subscription.SubmitWithNextAppStoreVersionKnown {
					skipped = append(skipped, reviewSubscriptionMutationSkip{Subscription: subscription, Reason: "next-version attachment state is unknown"})
					continue
				}
				if subscription.SubmitWithNextAppStoreVersion {
					removeIDs = append(removeIDs, strings.TrimSpace(subscription.ID))
					continue
				}
				skipped = append(skipped, reviewSubscriptionMutationSkip{Subscription: subscription, Reason: "not attached"})
			}

			removed := 0
			if len(removeIDs) > 0 {
				err = withWebSpinnerWith(d, "Removing subscription group from next app version", func() error {
					for _, subscriptionID := range removeIDs {
						if err := client.DeleteSubscriptionSubmission(requestCtx, subscriptionID); err != nil {
							return err
						}
						removed++
					}
					return nil
				})
				if err != nil {
					return reviewSubscriptionProgressError(err, "web review subscriptions remove-group", removed)
				}
			}

			refreshedSubscriptions, err := loadReviewSubscriptionsWithLabelWith(requestCtx, d, client, trimmedAppID, "Refreshing review subscriptions")
			if err != nil {
				return reviewSubscriptionProgressError(err, "web review subscriptions remove-group", removed)
			}
			refreshedGroup := findReviewSubscriptionsByGroup(refreshedSubscriptions, trimmedGroupID)

			changed, postRefreshSkipped := collectReviewSubscriptionGroupChanges(
				refreshedGroup,
				removeIDs,
				false,
				reviewSubscriptionRemoveUnchangedAfterRefreshReason(),
			)
			skipped = append(skipped, postRefreshSkipped...)

			payload := reviewSubscriptionGroupMutationOutput{
				AppID:              trimmedAppID,
				GroupID:            trimmedGroupID,
				GroupReferenceName: reviewSubscriptionGroupLabel(refreshedGroup, trimmedGroupID),
				Operation:          "remove-group",
				ChangedCount:       len(changed),
				SkippedCount:       len(skipped),
				Changed:            changed,
				Skipped:            skipped,
			}

			return d.PrintOutputWithRenderers(
				payload,
				*output.Output,
				*output.Pretty,
				func() error { return renderReviewSubscriptionGroupMutationTable(d, payload) },
				func() error { return renderReviewSubscriptionGroupMutationMarkdown(d, payload) },
			)
		},
	}
}

func reviewSubscriptionProgressError(err error, operation string, acknowledged int) error {
	err = withWebAuthHint(err, operation)
	if acknowledged == 0 {
		return err
	}
	recovery := fmt.Sprintf("Apple acknowledged %d subscription change(s). Check the app's current attachments with asc web review subscriptions list --app APP_ID before retrying. Only apply changes the list shows are still needed.", acknowledged)
	if hint := shared.JSONRecoveryHint(err); hint != "" {
		recovery += " " + hint
	}
	return shared.WithJSONRecoveryHint(fmt.Errorf("%d subscription change(s) acknowledged; check current attachments before retrying: %w", acknowledged, err), recovery)
}
