package submit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

var (
	// ReviewSubscriptionSubmittableVersionStates lists subscription and
	// subscription group version states that App Store Connect accepts as a
	// review submission item.
	ReviewSubscriptionSubmittableVersionStates = []asc.SubscriptionVersionState{
		asc.SubscriptionVersionStatePrepareForSubmission,
		asc.SubscriptionVersionStateReadyForReview,
		asc.SubscriptionVersionStateRejected,
		asc.SubscriptionVersionStateDeveloperRejected,
	}

	// ReviewSubscriptionApprovedVersionStates lists group version states
	// meaning a version passed review once.
	ReviewSubscriptionApprovedVersionStates = []string{"ACCEPTED", "APPROVED", "REPLACED_WITH_NEW_VERSION"}

	// ReviewSubscriptionAppVersionStates lists App Store version states that
	// can go on a review submission.
	ReviewSubscriptionAppVersionStates = []string{
		"DEVELOPER_REJECTED", "INVALID_BINARY", "METADATA_REJECTED", "PREPARE_FOR_SUBMISSION", "READY_FOR_REVIEW", "REJECTED",
	}
)

// ReviewSubscriptionRecord captures one subscription and its group as returned
// by the public App Store Connect API.
type ReviewSubscriptionRecord struct {
	ID                 string `json:"id"`
	GroupID            string `json:"groupId,omitempty"`
	GroupReferenceName string `json:"groupReferenceName,omitempty"`
	ProductID          string `json:"productId,omitempty"`
	Name               string `json:"name,omitempty"`
	State              string `json:"state,omitempty"`
}

// ReviewSubscriptionGroupVersion is one version of a subscription group.
type ReviewSubscriptionGroupVersion struct {
	ID    string
	State string
}

// ReviewSubscriptionDraftItem is a resource already present on a draft review
// submission.
type ReviewSubscriptionDraftItem struct {
	SubmissionID string
	ItemID       string
}

// ReviewSubscriptionDrafts holds an app's READY_FOR_REVIEW review
// submissions and the items already on them, keyed by itemType/resourceID.
type ReviewSubscriptionDrafts struct {
	IDs       []string
	Platforms map[string]asc.Platform
	Items     map[string]ReviewSubscriptionDraftItem
}

// FirstOfType returns the sorted-first resource ID of itemType on submissionID.
func (d ReviewSubscriptionDrafts) FirstOfType(submissionID string, itemType asc.ReviewSubmissionItemType) (string, bool) {
	prefix := string(itemType) + "/"
	keys := make([]string, 0)
	for key, item := range d.Items {
		if item.SubmissionID == submissionID && strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return "", false
	}
	slices.Sort(keys)
	return strings.TrimPrefix(keys[0], prefix), true
}

// ReviewSubscriptionDraftChoice identifies the target draft and whether this
// run created it.
type ReviewSubscriptionDraftChoice struct {
	ID      string
	Created bool
}

// ReviewSubscriptionPlannedItem is an item to stage (or confirm already on the
// draft) in a review submission.
type ReviewSubscriptionPlannedItem struct {
	ItemType       asc.ReviewSubmissionItemType
	ResourceID     string
	SubscriptionID string
}

// ReviewSubscriptionStagedItem is one item on the review submission that the
// command added or found there.
type ReviewSubscriptionStagedItem struct {
	ItemType               string `json:"itemType"`
	ResourceID             string `json:"resourceId"`
	ReviewSubmissionItemID string `json:"reviewSubmissionItemId"`
	SubscriptionID         string `json:"subscriptionId,omitempty"`
	Added                  bool   `json:"added"`
}

// ReviewSubmitSubscriptionPlan captures resolved subscription and companion
// group version items for `asc review submit`.
type ReviewSubmitSubscriptionPlan struct {
	First          bool
	Drafts         ReviewSubscriptionDrafts
	Planned        []ReviewSubscriptionPlannedItem
	NamedKeys      map[string]bool
	CompanionNotes []string
	SkipNotices    []string
}

// ReviewItemKey formats a stable map key for a review submission item target.
func ReviewItemKey(itemType asc.ReviewSubmissionItemType, resourceID string) string {
	return string(itemType) + "/" + strings.TrimSpace(resourceID)
}

// LoadAPIReviewSubscriptions lists every subscription of appID with its owning
// group via public App Store Connect endpoints.
func LoadAPIReviewSubscriptions(ctx context.Context, client *asc.Client, appID string) ([]ReviewSubscriptionRecord, error) {
	firstGroups, err := client.GetSubscriptionGroups(ctx, appID, asc.Limit[asc.SubscriptionGroupsOption](200))
	if err != nil {
		return nil, fmt.Errorf("list subscription groups: %w", err)
	}
	subscriptions := []ReviewSubscriptionRecord{}
	err = asc.PaginateEach(ctx, firstGroups, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
		return client.GetSubscriptionGroups(ctx, appID, asc.NextURL[asc.SubscriptionGroupsOption](next))
	}, func(page asc.PaginatedResponse) error {
		groups, ok := page.(*asc.SubscriptionGroupsResponse)
		if !ok {
			return fmt.Errorf("unexpected subscription groups page type %T", page)
		}
		for _, group := range groups.Data {
			groupID := strings.TrimSpace(group.ID)
			firstSubs, err := client.GetSubscriptions(ctx, groupID, asc.Limit[asc.SubscriptionsOption](200))
			if err != nil {
				return fmt.Errorf("list subscriptions in group %q: %w", groupID, err)
			}
			err = asc.PaginateEach(ctx, firstSubs, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
				return client.GetSubscriptions(ctx, groupID, asc.NextURL[asc.SubscriptionsOption](next))
			}, func(page asc.PaginatedResponse) error {
				subs, ok := page.(*asc.SubscriptionsResponse)
				if !ok {
					return fmt.Errorf("unexpected subscriptions page type %T", page)
				}
				for _, sub := range subs.Data {
					subscriptions = append(subscriptions, ReviewSubscriptionRecord{
						ID:                 strings.TrimSpace(sub.ID),
						GroupID:            groupID,
						GroupReferenceName: strings.TrimSpace(group.Attributes.ReferenceName),
						ProductID:          strings.TrimSpace(sub.Attributes.ProductID),
						Name:               strings.TrimSpace(sub.Attributes.Name),
						State:              strings.TrimSpace(sub.Attributes.State),
					})
				}
				return nil
			})
			if err != nil {
				return fmt.Errorf("list subscriptions in group %q: %w", groupID, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list subscription groups: %w", err)
	}
	return subscriptions, nil
}

func fetchAllSubscriptionVersions(ctx context.Context, client *asc.Client, subscriptionID string) ([]asc.Resource[asc.SubscriptionVersionAttributes], error) {
	versions := []asc.Resource[asc.SubscriptionVersionAttributes]{}
	first, err := client.GetSubscriptionVersions(ctx, subscriptionID, asc.Limit[asc.SubscriptionVersionsOption](200))
	if err == nil {
		err = asc.PaginateEach(ctx, first, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
			next, err := asc.ScopedContinuationURL(next, fmt.Sprintf("/v1/subscriptions/%s/versions", subscriptionID))
			if err != nil {
				return nil, err
			}
			return client.GetSubscriptionVersions(ctx, subscriptionID, asc.NextURL[asc.SubscriptionVersionsOption](next))
		}, func(page asc.PaginatedResponse) error {
			resp, ok := page.(*asc.SubscriptionVersionsResponse)
			if !ok {
				return fmt.Errorf("unexpected subscription versions page type %T", page)
			}
			versions = append(versions, resp.Data...)
			return nil
		})
	}
	if err != nil {
		return nil, fmt.Errorf("list versions of subscription %q: %w", subscriptionID, err)
	}
	return versions, nil
}

// ResolveReviewSubscriptionVersion returns subscriptionID's single submittable
// version ID, or "" and observed states when none can be submitted.
func ResolveReviewSubscriptionVersion(ctx context.Context, client *asc.Client, subscriptionID string) (string, []string, error) {
	versions, err := fetchAllSubscriptionVersions(ctx, client, subscriptionID)
	if err != nil {
		return "", nil, err
	}
	selected := ""
	states := []string{}
	for _, version := range versions {
		states = append(states, string(version.Attributes.State))
		if !slices.Contains(ReviewSubscriptionSubmittableVersionStates, version.Attributes.State) {
			continue
		}
		if selected != "" && selected != version.ID {
			return "", nil, fmt.Errorf("subscription %q has more than one version that can be submitted; refusing to attach", subscriptionID)
		}
		selected = strings.TrimSpace(version.ID)
	}
	return selected, states, nil
}

// LoadReviewSubscriptionDrafts lists the app's READY_FOR_REVIEW drafts and
// the app store version, subscription group version, and subscription version
// items already on them.
func LoadReviewSubscriptionDrafts(ctx context.Context, client *asc.Client, appID string) (ReviewSubscriptionDrafts, error) {
	drafts := ReviewSubscriptionDrafts{
		Platforms: map[string]asc.Platform{},
		Items:     map[string]ReviewSubscriptionDraftItem{},
	}
	submissions, err := shared.FetchAllReviewSubmissions(ctx, client, appID,
		asc.WithReviewSubmissionsStates([]string{string(asc.ReviewSubmissionStateReadyForReview)}),
		asc.Limit[asc.ReviewSubmissionsOption](200),
	)
	if err != nil {
		return drafts, fmt.Errorf("list draft review submissions: %w", err)
	}
	for _, submission := range submissions {
		submissionID := strings.TrimSpace(submission.ID)
		if submissionID == "" || submission.Attributes.SubmissionState != asc.ReviewSubmissionStateReadyForReview {
			continue
		}
		drafts.IDs = append(drafts.IDs, submissionID)
		drafts.Platforms[submissionID] = submission.Attributes.Platform
		if err := CollectReviewSubscriptionDraftItems(ctx, client, submissionID, drafts.Items); err != nil {
			return drafts, err
		}
	}
	return drafts, nil
}

// CollectReviewSubscriptionDraftItems populates into with active app version,
// subscription group version, and subscription version items on submissionID.
func CollectReviewSubscriptionDraftItems(ctx context.Context, client *asc.Client, submissionID string, into map[string]ReviewSubscriptionDraftItem) error {
	first, err := client.GetReviewSubmissionItems(ctx, submissionID,
		asc.WithReviewSubmissionItemsInclude([]string{"appStoreVersion", "subscriptionGroupVersion", "subscriptionVersion"}),
		asc.Limit[asc.ReviewSubmissionItemsOption](200),
	)
	if err != nil {
		return fmt.Errorf("list items of review submission %q: %w", submissionID, err)
	}
	err = asc.PaginateEach(ctx, first, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
		return client.GetReviewSubmissionItems(ctx, submissionID, asc.NextURL[asc.ReviewSubmissionItemsOption](next))
	}, func(page asc.PaginatedResponse) error {
		items, ok := page.(*asc.ReviewSubmissionItemsResponse)
		if !ok {
			return fmt.Errorf("unexpected review submission items page type %T", page)
		}
		for _, item := range items.Data {
			if strings.EqualFold(strings.TrimSpace(item.Attributes.State), "REMOVED") || item.Relationships == nil {
				continue
			}
			for itemType, rel := range map[asc.ReviewSubmissionItemType]*asc.Relationship{
				asc.ReviewSubmissionItemTypeAppStoreVersion:          item.Relationships.AppStoreVersion,
				asc.ReviewSubmissionItemTypeSubscriptionGroupVersion: item.Relationships.SubscriptionGroupVersion,
				asc.ReviewSubmissionItemTypeSubscriptionVersion:      item.Relationships.SubscriptionVersion,
			} {
				if rel == nil || strings.TrimSpace(rel.Data.ID) == "" {
					continue
				}
				into[ReviewItemKey(itemType, strings.TrimSpace(rel.Data.ID))] = ReviewSubscriptionDraftItem{
					SubmissionID: submissionID,
					ItemID:       strings.TrimSpace(item.ID),
				}
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("list items of review submission %q: %w", submissionID, err)
	}
	return nil
}

// FindReviewSubscriptionRecord resolves selector against subscriptions by exact
// ID first, then exact product ID or name.
func FindReviewSubscriptionRecord(subscriptions []ReviewSubscriptionRecord, selector string) (*ReviewSubscriptionRecord, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return nil, fmt.Errorf("subscription selector is %w", inputerror.ErrRequired)
	}

	var idMatches []ReviewSubscriptionRecord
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

// FindReviewSubscriptionRecordsByGroup filters subscriptions belonging to groupID.
func FindReviewSubscriptionRecordsByGroup(subscriptions []ReviewSubscriptionRecord, groupID string) []ReviewSubscriptionRecord {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return nil
	}
	filtered := make([]ReviewSubscriptionRecord, 0)
	for _, subscription := range subscriptions {
		if strings.TrimSpace(subscription.GroupID) == groupID {
			filtered = append(filtered, subscription)
		}
	}
	return filtered
}

// FindReviewSubscriptionGroupRecord resolves selector against deduplicated
// subscription groups by ID first, then exact reference name.
func FindReviewSubscriptionGroupRecord(subscriptions []ReviewSubscriptionRecord, selector string) (*ReviewSubscriptionRecord, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return nil, fmt.Errorf("subscription group selector is %w", inputerror.ErrRequired)
	}

	groups := make([]ReviewSubscriptionRecord, 0)
	groupIndexes := make(map[string]int)
	for _, subscription := range subscriptions {
		groupID := strings.TrimSpace(subscription.GroupID)
		if groupID == "" {
			continue
		}
		if index, ok := groupIndexes[groupID]; ok {
			if strings.TrimSpace(groups[index].GroupReferenceName) == "" && strings.TrimSpace(subscription.GroupReferenceName) != "" {
				groups[index].GroupReferenceName = strings.TrimSpace(subscription.GroupReferenceName)
			}
			continue
		}
		groupIndexes[groupID] = len(groups)
		groups = append(groups, ReviewSubscriptionRecord{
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

// WithReviewSelectorDiagnostic attaches validation diagnostics only to the
// selector-resolution errors returned by FindReviewSubscriptionRecord and
// FindReviewSubscriptionGroupRecord, preserving other errors as-is.
func WithReviewSelectorDiagnostic(err error, parameter string) error {
	code := shared.DiagnosticInvalidInput
	switch diagnostic, _ := shared.DiagnosticFromError(err); {
	case err == nil:
		return nil
	case diagnostic.Code == shared.DiagnosticResourceNotFound:
		code = shared.DiagnosticResourceNotFound
	case errors.Is(err, inputerror.ErrRequired), shared.IsAmbiguousSelection(err):
	default:
		return err
	}
	return shared.WithDiagnostic(shared.NewValidationError(err), code, parameter)
}

// ReviewSubscriptionNotReadyError tags an error with state_not_ready diagnostics.
func ReviewSubscriptionNotReadyError(err error, parameter string) error {
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, parameter)
}

// ReviewSubscriptionMissingMetadataError reports a MISSING_METADATA
// subscription with a readiness diagnostic and validation hint.
func ReviewSubscriptionMissingMetadataError(commandPrefix, appID, subscriptionID string) error {
	prefix := ""
	if strings.TrimSpace(commandPrefix) != "" {
		prefix = strings.TrimSpace(commandPrefix) + ": "
	}
	return &shared.HintedError{
		Err:  ReviewSubscriptionNotReadyError(fmt.Errorf("%ssubscription %q is MISSING_METADATA, so App Store Connect will not accept it on a review submission; nothing was sent", prefix, subscriptionID), "--subscription-id"),
		Hint: fmt.Sprintf("Run `asc validate subscriptions --app %q` to see what is missing, then retry.", appID),
	}
}

// ReviewSubscriptionNoVersionError reports a subscription with no submittable
// version and suggests creating a new version.
func ReviewSubscriptionNoVersionError(commandPrefix, subscriptionID string, states []string) error {
	prefix := ""
	if strings.TrimSpace(commandPrefix) != "" {
		prefix = strings.TrimSpace(commandPrefix) + ": "
	}
	seen := "none"
	if len(states) > 0 {
		seen = strings.Join(states, ", ")
	}
	return &shared.HintedError{
		Err: ReviewSubscriptionNotReadyError(fmt.Errorf("%ssubscription %q has no version that can be added to a review submission (version states: %s)", prefix, subscriptionID, seen), "--subscription-id"),
		Hint: fmt.Sprintf(
			"A version in WAITING_FOR_REVIEW or IN_REVIEW is already submitted. Create a new one with `asc subscriptions versions create --subscription-id %q`, then retry.",
			subscriptionID,
		),
	}
}

// LoadReviewSubscriptionGroupVersions reads the version history of every
// subscription group represented in subscriptions.
func LoadReviewSubscriptionGroupVersions(ctx context.Context, client *asc.Client, subscriptions []ReviewSubscriptionRecord) (map[string][]ReviewSubscriptionGroupVersion, error) {
	byGroup := map[string][]ReviewSubscriptionGroupVersion{}
	for _, subscription := range subscriptions {
		groupID := strings.TrimSpace(subscription.GroupID)
		if _, seen := byGroup[groupID]; seen || groupID == "" {
			continue
		}
		byGroup[groupID] = []ReviewSubscriptionGroupVersion{}
		first, err := client.GetSubscriptionGroupVersions(ctx, groupID, asc.Limit[asc.SubscriptionGroupVersionsOption](200))
		if err == nil {
			err = asc.PaginateEach(ctx, first, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
				next, err := asc.ScopedContinuationURL(next, fmt.Sprintf("/v1/subscriptionGroups/%s/versions", groupID))
				if err != nil {
					return nil, err
				}
				return client.GetSubscriptionGroupVersions(ctx, groupID, asc.NextURL[asc.SubscriptionGroupVersionsOption](next))
			}, func(page asc.PaginatedResponse) error {
				versions, ok := page.(*asc.SubscriptionGroupVersionsResponse)
				if !ok {
					return fmt.Errorf("unexpected subscription group versions page type %T", page)
				}
				for _, version := range versions.Data {
					byGroup[groupID] = append(byGroup[groupID], ReviewSubscriptionGroupVersion{
						ID:    strings.TrimSpace(version.ID),
						State: strings.TrimSpace(version.Attributes.State),
					})
				}
				return nil
			})
		}
		if err != nil {
			return nil, fmt.Errorf("list versions of subscription group %q: %w", groupID, err)
		}
	}
	return byGroup, nil
}

// GroupWasApproved reports whether any version of a subscription group has
// previously passed App Review.
func GroupWasApproved(versions []ReviewSubscriptionGroupVersion) bool {
	return slices.ContainsFunc(versions, func(version ReviewSubscriptionGroupVersion) bool {
		return slices.Contains(ReviewSubscriptionApprovedVersionStates, version.State)
	})
}

// AppHasApprovedSubscription reports whether the app passed subscription review
// before, judged by group version history and by post-approval subscription
// states.
func AppHasApprovedSubscription(subscriptions []ReviewSubscriptionRecord, groupVersions map[string][]ReviewSubscriptionGroupVersion) bool {
	for _, versions := range groupVersions {
		if GroupWasApproved(versions) {
			return true
		}
	}
	return slices.ContainsFunc(subscriptions, func(subscription ReviewSubscriptionRecord) bool {
		return validation.SubscriptionWasApproved(subscription.State)
	})
}

// PlanReviewSubscriptionGroupVersion resolves the submittable group version
// item needed whenever groupID has never been approved.
func PlanReviewSubscriptionGroupVersion(
	groupID string,
	groupVersions map[string][]ReviewSubscriptionGroupVersion,
	drafts ReviewSubscriptionDrafts,
	draftID string,
	diagnosticFlag string,
	conflictError func(selectedGroupVersionID string, other ReviewSubscriptionDraftItem) error,
) (*ReviewSubscriptionPlannedItem, error) {
	versions := groupVersions[groupID]
	if GroupWasApproved(versions) {
		return nil, nil
	}
	selected := ""
	for _, version := range versions {
		if slices.Contains(ReviewSubscriptionSubmittableVersionStates, asc.SubscriptionVersionState(version.State)) {
			selected = version.ID
		}
	}
	if selected == "" {
		return nil, &shared.HintedError{
			Err:  ReviewSubscriptionNotReadyError(fmt.Errorf("subscription group %q has never been approved and has no version that can be submitted; nothing was sent", groupID), diagnosticFlag),
			Hint: fmt.Sprintf("Create one with `asc subscriptions groups versions create --group-id %q`, then retry.", groupID),
		}
	}
	if other, ok := drafts.Items[ReviewItemKey(asc.ReviewSubmissionItemTypeSubscriptionGroupVersion, selected)]; ok && other.SubmissionID != strings.TrimSpace(draftID) {
		if conflictError != nil {
			return nil, conflictError(selected, other)
		}
		return nil, fmt.Errorf("subscription group version %s is on review submission %s; remove it there first with `asc review items remove --id %q --confirm`", selected, other.SubmissionID, other.ItemID)
	}
	return &ReviewSubscriptionPlannedItem{
		ItemType:   asc.ReviewSubmissionItemTypeSubscriptionGroupVersion,
		ResourceID: selected,
	}, nil
}

// PlanReviewSubscriptionCompanions returns companion items required alongside a
// standalone subscription attach flow: an app version when the app has no
// approved subscription yet, and a group version when the group was never approved.
func PlanReviewSubscriptionCompanions(
	ctx context.Context,
	client *asc.Client,
	appID, groupID string,
	groupVersions map[string][]ReviewSubscriptionGroupVersion,
	first bool,
	drafts ReviewSubscriptionDrafts,
	draftID string,
) ([]ReviewSubscriptionPlannedItem, error) {
	planned := []ReviewSubscriptionPlannedItem{}
	if !first {
		// The app passed subscription review before; no app version needed.
	} else if versionID, ok := drafts.FirstOfType(draftID, asc.ReviewSubmissionItemTypeAppStoreVersion); ok {
		planned = append(planned, ReviewSubscriptionPlannedItem{
			ItemType:   asc.ReviewSubmissionItemTypeAppStoreVersion,
			ResourceID: versionID,
		})
	} else {
		platform := drafts.Platforms[draftID]
		versions, err := client.GetAppStoreVersions(ctx, appID,
			asc.WithAppStoreVersionsPlatforms([]string{string(platform)}),
			asc.WithAppStoreVersionsVersionStates(ReviewSubscriptionAppVersionStates),
			asc.Limit[asc.AppStoreVersionsOption](200),
		)
		if err != nil {
			return nil, fmt.Errorf("list app versions of app %q: %w", appID, err)
		}
		switch len(versions.Data) {
		case 0:
			return nil, &shared.HintedError{
				Err:  ReviewSubscriptionNotReadyError(fmt.Errorf("app %s has no approved subscription yet, so App Store Connect reviews this one with an app version, and the app has no %s version that can be submitted; nothing was sent", appID, platform), "--app"),
				Hint: fmt.Sprintf("Create one with `asc versions create --app %q --platform %s --version VERSION`, then retry.", appID, platform),
			}
		case 1:
		default:
			return nil, fmt.Errorf("app %s has more than one %s version that can be submitted; refusing to choose", appID, platform)
		}
		versionID := strings.TrimSpace(versions.Data[0].ID)
		if other, ok := drafts.Items[ReviewItemKey(asc.ReviewSubmissionItemTypeAppStoreVersion, versionID)]; ok && other.SubmissionID != draftID {
			return nil, fmt.Errorf("app version %s is on review submission %s; add the subscription there with --submission %s", versionID, other.SubmissionID, other.SubmissionID)
		}
		planned = append(planned, ReviewSubscriptionPlannedItem{
			ItemType:   asc.ReviewSubmissionItemTypeAppStoreVersion,
			ResourceID: versionID,
		})
	}

	groupItem, err := PlanReviewSubscriptionGroupVersion(groupID, groupVersions, drafts, draftID, "--group-id", func(selected string, other ReviewSubscriptionDraftItem) error {
		return fmt.Errorf("subscription group version %s is on review submission %s; add the subscription there with --submission %s", selected, other.SubmissionID, other.SubmissionID)
	})
	if err != nil {
		return nil, err
	}
	if groupItem != nil {
		planned = append(planned, *groupItem)
	}
	return planned, nil
}

type reviewSubmissionConflictError struct {
	err error
}

func (e *reviewSubmissionConflictError) Error() string        { return e.err.Error() }
func (e *reviewSubmissionConflictError) Unwrap() error        { return e.err }
func (e *reviewSubmissionConflictError) Is(target error) bool { return target == asc.ErrConflict }

func reviewSubmissionConflict(err error, parameter string) error {
	return shared.WithDiagnostic(&reviewSubmissionConflictError{err: err}, shared.DiagnosticResourceConflict, parameter)
}

func resolveReviewSubscriptionGroupRecord(subscriptions []ReviewSubscriptionRecord, selector, flagName string) (*ReviewSubscriptionRecord, error) {
	selected, err := FindReviewSubscriptionGroupRecord(subscriptions, selector)
	if err != nil {
		if strings.TrimSpace(flagName) != "" {
			return nil, shared.WithSelectorFlag(err, flagName)
		}
		return nil, err
	}
	return selected, nil
}

// CheckReviewSubmitSubscriptionSelectors plans the requested subscriptions
// the way the submit does, without changing anything, so a caller can stop
// before a step it cannot undo.
func CheckReviewSubmitSubscriptionSelectors(ctx context.Context, d *shared.Deps, client *asc.Client, appID, platform, versionID string, subscriptionSelectors, groupSelectors []string) error {
	prepared, err := prepareReviewSubmissionForDryRun(ctx, d.IO.ErrOut, client, appID, platform, versionID, func(string) {})
	if err != nil {
		return fmt.Errorf("prepare review submission: %w", err)
	}
	_, err = PlanReviewSubmitSubscriptions(ctx, client, appID, prepared.reuseSubmissionID, subscriptionSelectors, groupSelectors)
	return err
}

// PlanReviewSubmitSubscriptions resolves repeatable --subscription-id and
// --subscription-group-id flags into deduplicated, ready-to-stage items for an
// already-chosen app version in `asc review submit`.
func PlanReviewSubmitSubscriptions(
	ctx context.Context,
	client *asc.Client,
	appID, targetDraftID string,
	subscriptionSelectors, groupSelectors []string,
) (ReviewSubmitSubscriptionPlan, error) {
	plan := ReviewSubmitSubscriptionPlan{
		NamedKeys: map[string]bool{},
	}
	if len(subscriptionSelectors) == 0 && len(groupSelectors) == 0 {
		return plan, nil
	}

	subscriptions, err := LoadAPIReviewSubscriptions(ctx, client, appID)
	if err != nil {
		return plan, err
	}
	groupVersions, err := LoadReviewSubscriptionGroupVersions(ctx, client, subscriptions)
	if err != nil {
		return plan, err
	}
	drafts, err := LoadReviewSubscriptionDrafts(ctx, client, appID)
	if err != nil {
		return plan, err
	}

	plan.Drafts = drafts
	plan.First = !AppHasApprovedSubscription(subscriptions, groupVersions)
	trimmedDraftID := strings.TrimSpace(targetDraftID)

	seenSubs := map[string]struct{}{}
	seenGroups := map[string]struct{}{}
	seenRequestedGroups := map[string]struct{}{}
	groupOrder := []string{}
	groupDiagFlag := map[string]string{}
	groupSubItems := map[string][]ReviewSubscriptionPlannedItem{}

	registerGroup := func(groupID, diagFlag string) {
		if _, ok := seenGroups[groupID]; !ok {
			seenGroups[groupID] = struct{}{}
			groupOrder = append(groupOrder, groupID)
			groupDiagFlag[groupID] = diagFlag
		}
	}

	for _, rawSelector := range subscriptionSelectors {
		selector := strings.TrimSpace(rawSelector)
		if selector == "" {
			continue
		}
		selected, err := FindReviewSubscriptionRecord(subscriptions, selector)
		if err != nil {
			return plan, fmt.Errorf("subscription lookup for app %q failed: %w", appID, WithReviewSelectorDiagnostic(err, "--subscription-id"))
		}
		if _, dup := seenSubs[selected.ID]; dup {
			continue
		}
		if strings.EqualFold(selected.State, "MISSING_METADATA") {
			return plan, ReviewSubscriptionMissingMetadataError("", appID, selected.ID)
		}
		subVersionID, states, err := ResolveReviewSubscriptionVersion(ctx, client, selected.ID)
		if err != nil {
			return plan, err
		}
		if subVersionID == "" {
			return plan, ReviewSubscriptionNoVersionError("", selected.ID, states)
		}
		if existing, ok := drafts.Items[ReviewItemKey(asc.ReviewSubmissionItemTypeSubscriptionVersion, subVersionID)]; ok && existing.SubmissionID != trimmedDraftID {
			return plan, reviewSubmissionConflict(
				fmt.Errorf(
					"subscription %q is already on review submission %s; remove it there first with `asc review items remove --id %q --confirm`",
					selected.ID,
					existing.SubmissionID,
					existing.ItemID,
				),
				"--subscription-id",
			)
		}
		seenSubs[selected.ID] = struct{}{}
		groupID := strings.TrimSpace(selected.GroupID)
		registerGroup(groupID, "--subscription-id")
		groupSubItems[groupID] = append(groupSubItems[groupID], ReviewSubscriptionPlannedItem{
			ItemType:       asc.ReviewSubmissionItemTypeSubscriptionVersion,
			ResourceID:     subVersionID,
			SubscriptionID: selected.ID,
		})
	}

	for _, rawSelector := range groupSelectors {
		selector := strings.TrimSpace(rawSelector)
		if selector == "" {
			continue
		}
		selectedGroup, err := resolveReviewSubscriptionGroupRecord(subscriptions, selector, "--subscription-group-id")
		if err != nil {
			return plan, fmt.Errorf("subscription group lookup for app %q failed: %w", appID, WithReviewSelectorDiagnostic(err, "--subscription-group-id"))
		}
		groupID := strings.TrimSpace(selectedGroup.GroupID)
		if _, dup := seenRequestedGroups[groupID]; dup {
			continue
		}
		seenRequestedGroups[groupID] = struct{}{}
		registerGroup(groupID, "--subscription-group-id")
		groupDiagFlag[groupID] = "--subscription-group-id"

		groupSubscriptions := FindReviewSubscriptionRecordsByGroup(subscriptions, groupID)
		eligibleCount := 0
		var skipReasons []string
		for _, sub := range groupSubscriptions {
			if _, dup := seenSubs[sub.ID]; dup {
				eligibleCount++
				continue
			}
			if strings.EqualFold(sub.State, "MISSING_METADATA") {
				reason := fmt.Sprintf("state is MISSING_METADATA; run `asc validate subscriptions --app %q` to see what is missing", appID)
				skipReasons = append(skipReasons, fmt.Sprintf("%s: %s", sub.ID, reason))
				plan.SkipNotices = append(plan.SkipNotices, fmt.Sprintf("Skipped subscription %s in group %s (%s).", sub.ID, groupID, reason))
				continue
			}
			subVersionID, states, err := ResolveReviewSubscriptionVersion(ctx, client, sub.ID)
			if err != nil {
				return plan, err
			}
			if subVersionID == "" {
				seenStates := "none"
				if len(states) > 0 {
					seenStates = strings.Join(states, ", ")
				}
				reason := fmt.Sprintf("no version that can be submitted (version states: %s)", seenStates)
				skipReasons = append(skipReasons, fmt.Sprintf("%s: %s", sub.ID, reason))
				plan.SkipNotices = append(plan.SkipNotices, fmt.Sprintf("Skipped subscription %s in group %s (%s).", sub.ID, groupID, reason))
				continue
			}
			if existing, ok := drafts.Items[ReviewItemKey(asc.ReviewSubmissionItemTypeSubscriptionVersion, subVersionID)]; ok && existing.SubmissionID != trimmedDraftID {
				return plan, reviewSubmissionConflict(
					fmt.Errorf(
						"subscription %q in group %q is already on review submission %s; remove it there first with `asc review items remove --id %q --confirm`",
						sub.ID,
						groupID,
						existing.SubmissionID,
						existing.ItemID,
					),
					"--subscription-group-id",
				)
			}
			seenSubs[sub.ID] = struct{}{}
			eligibleCount++
			groupSubItems[groupID] = append(groupSubItems[groupID], ReviewSubscriptionPlannedItem{
				ItemType:       asc.ReviewSubmissionItemTypeSubscriptionVersion,
				ResourceID:     subVersionID,
				SubscriptionID: sub.ID,
			})
		}
		if eligibleCount == 0 {
			return plan, ReviewSubscriptionNotReadyError(
				fmt.Errorf("group %q has no subscription that can be added to a review submission (%s)", groupID, strings.Join(skipReasons, "; ")),
				"--subscription-group-id",
			)
		}
	}

	seenPlannedKeys := map[string]struct{}{}
	addPlanned := func(item ReviewSubscriptionPlannedItem) {
		key := ReviewItemKey(item.ItemType, item.ResourceID)
		if _, ok := seenPlannedKeys[key]; ok {
			return
		}
		seenPlannedKeys[key] = struct{}{}
		plan.Planned = append(plan.Planned, item)
		plan.NamedKeys[key] = true
	}

	unapprovedGroupParts := []string{}
	for _, groupID := range groupOrder {
		if groupID != "" {
			diagFlag := groupDiagFlag[groupID]
			groupItem, err := PlanReviewSubscriptionGroupVersion(groupID, groupVersions, drafts, trimmedDraftID, diagFlag, func(selected string, other ReviewSubscriptionDraftItem) error {
				return reviewSubmissionConflict(
					fmt.Errorf(
						"subscription group version %s is on review submission %s; remove it there first with `asc review items remove --id %q --confirm`",
						selected,
						other.SubmissionID,
						other.ItemID,
					),
					diagFlag,
				)
			})
			if err != nil {
				return plan, err
			}
			if groupItem != nil {
				addPlanned(*groupItem)
				unapprovedGroupParts = append(unapprovedGroupParts, fmt.Sprintf("%s %s", groupItem.ItemType, groupItem.ResourceID))
			}
		}
		for _, subItem := range groupSubItems[groupID] {
			addPlanned(subItem)
		}
	}

	if len(unapprovedGroupParts) > 0 {
		if plan.First {
			plan.CompanionNotes = append(plan.CompanionNotes, fmt.Sprintf(
				"App %s has no approved subscription yet, so its first subscription goes on the review submission with %s.",
				appID,
				strings.Join(unapprovedGroupParts, " and "),
			))
		} else {
			plan.CompanionNotes = append(plan.CompanionNotes, fmt.Sprintf(
				"Subscription group was never approved, so the review submission also gets %s.",
				strings.Join(unapprovedGroupParts, " and "),
			))
		}
	}

	return plan, nil
}

// ApplyReviewSubscriptionItems adds planned items not already present on
// draft.ID in order. When one fails, it rolls back every item added by this run
// (including priorAdded). The draft itself stays.
func ApplyReviewSubscriptionItems(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	drafts ReviewSubscriptionDrafts,
	draft ReviewSubscriptionDraftChoice,
	planned []ReviewSubscriptionPlannedItem,
	priorAdded []ReviewSubscriptionStagedItem,
	emit func(string),
) ([]ReviewSubscriptionStagedItem, error) {
	items := make([]ReviewSubscriptionStagedItem, 0, len(planned))
	for _, plan := range planned {
		if existing, ok := drafts.Items[ReviewItemKey(plan.ItemType, plan.ResourceID)]; ok && existing.SubmissionID == draft.ID {
			items = append(items, ReviewSubscriptionStagedItem{
				ItemType:               string(plan.ItemType),
				ResourceID:             plan.ResourceID,
				ReviewSubmissionItemID: existing.ItemID,
				SubscriptionID:         plan.SubscriptionID,
			})
			continue
		}
		created, err := client.CreateReviewSubmissionItem(ctx, draft.ID, plan.ItemType, plan.ResourceID)
		if err == nil && strings.TrimSpace(created.Data.ID) == "" {
			err = fmt.Errorf("response has no id")
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				err = fmt.Errorf("add %s %q to review submission %q: %w (the request may still have reached App Store Connect; check with `asc review items list --submission %q`)", plan.ItemType, plan.ResourceID, draft.ID, err, draft.ID)
			} else {
				err = fmt.Errorf("add %s %q to review submission %q: %w", plan.ItemType, plan.ResourceID, draft.ID, err)
			}
			rollbackItems := append(slices.Clone(priorAdded), items...)
			return nil, RollbackReviewSubscriptionItems(ctx, d, client, draft, rollbackItems, err, emit)
		}
		items = append(items, ReviewSubscriptionStagedItem{
			ItemType:               string(plan.ItemType),
			ResourceID:             plan.ResourceID,
			ReviewSubmissionItemID: strings.TrimSpace(created.Data.ID),
			SubscriptionID:         plan.SubscriptionID,
			Added:                  true,
		})
	}
	return items, nil
}

// RollbackReviewSubscriptionItems removes only the items with Added=true in
// reverse order under a fresh timeout. A draft this run created stays, and a
// note says how to reuse it. When emit is non-nil, each note goes to stderr.
func RollbackReviewSubscriptionItems(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	draft ReviewSubscriptionDraftChoice,
	items []ReviewSubscriptionStagedItem,
	causeErr error,
	emit func(string),
) error {
	// Undo on a fresh timeout that ignores the command's deadline and Ctrl-C,
	// so a timed-out or interrupted failure still cleans up after itself.
	// Ctrl-C cannot stop it, so the whole undo keeps one deadline of its own.
	ctx, cancel := d.ResolvedTimeout(context.WithoutCancel(ctx), asc.DefaultTimeout)
	defer cancel()

	notes := []string{}
	for _, item := range slices.Backward(items) {
		if !item.Added || strings.TrimSpace(item.ReviewSubmissionItemID) == "" {
			continue
		}
		if err := client.DeleteReviewSubmissionItem(ctx, item.ReviewSubmissionItemID); asc.IsNotFound(err) {
			notes = append(notes, fmt.Sprintf("review item %s (%s %s), which this run added, was already removed", item.ReviewSubmissionItemID, item.ItemType, item.ResourceID))
			continue
		} else if err != nil {
			notes = append(notes, fmt.Sprintf("could not remove review item %s (%s %s), which this run added: %v; remove it with `asc review items remove --id %q --confirm`", item.ReviewSubmissionItemID, item.ItemType, item.ResourceID, err, item.ReviewSubmissionItemID))
			continue
		}
		notes = append(notes, fmt.Sprintf("removed review item %s (%s %s), which this run added", item.ReviewSubmissionItemID, item.ItemType, item.ResourceID))
	}
	if draft.Created {
		// The draft stays: App Store Connect cancels only a submission that was
		// submitted, which this run did not do.
		notes = append(notes, fmt.Sprintf("kept review submission %s, which this run created: App Store Connect does not cancel an unsubmitted draft. Check it with `asc review submissions-get --id %q --include items`; run this command again to reuse it, or remove an item with `asc review items remove --id ITEM_ID --confirm`", draft.ID, draft.ID))
	}
	if emit != nil {
		for _, note := range notes {
			emit(shared.SanitizeTerminal("Rollback: " + note))
		}
	}
	if len(notes) == 0 {
		return causeErr
	}
	return fmt.Errorf("%w (%s)", causeErr, strings.Join(notes, "; "))
}

func verifyOpenSubmissionIncludesSubscriptions(
	ctx context.Context,
	client *asc.Client,
	appID, versionID string,
	open openReviewSubmission,
	subscriptionSelectors, groupSelectors []string,
) error {
	openItems := map[string]ReviewSubscriptionDraftItem{}
	if err := CollectReviewSubscriptionDraftItems(ctx, client, open.id, openItems); err != nil {
		return fmt.Errorf("inspect open review submission %s: %w", open.id, err)
	}
	subscriptions, err := LoadAPIReviewSubscriptions(ctx, client, appID)
	if err != nil {
		return err
	}

	versionsBySubscription := map[string][]asc.Resource[asc.SubscriptionVersionAttributes]{}
	// subscriptionInOpenSubmission reports whether the open submission holds
	// the subscription and, if not, whether it has a version left to submit.
	subscriptionInOpenSubmission := func(subID string) (included, submittable bool, err error) {
		versions, ok := versionsBySubscription[subID]
		if !ok {
			versions, err = fetchAllSubscriptionVersions(ctx, client, subID)
			if err != nil {
				return false, false, err
			}
			versionsBySubscription[subID] = versions
		}
		for _, version := range versions {
			if _, ok := openItems[ReviewItemKey(asc.ReviewSubmissionItemTypeSubscriptionVersion, strings.TrimSpace(version.ID))]; ok {
				return true, false, nil
			}
			submittable = submittable || slices.Contains(ReviewSubscriptionSubmittableVersionStates, version.Attributes.State)
		}
		return false, submittable, nil
	}

	for _, rawSelector := range subscriptionSelectors {
		selector := strings.TrimSpace(rawSelector)
		if selector == "" {
			continue
		}
		selected, err := FindReviewSubscriptionRecord(subscriptions, selector)
		if err != nil {
			return fmt.Errorf("subscription lookup for app %q failed: %w", appID, WithReviewSelectorDiagnostic(err, "--subscription-id"))
		}
		included, _, err := subscriptionInOpenSubmission(selected.ID)
		if err != nil {
			return err
		}
		if !included {
			return reviewSubmissionConflict(
				fmt.Errorf(
					"version %s is already in review submission %s (%s), which does not include subscription %q; cancel it with `asc submit cancel --version-id %q --confirm` before resubmitting with those subscriptions",
					versionID, open.id, open.state, selected.ID, versionID,
				),
				"--subscription-id",
			)
		}
	}

	for _, rawSelector := range groupSelectors {
		selector := strings.TrimSpace(rawSelector)
		if selector == "" {
			continue
		}
		selectedGroup, err := resolveReviewSubscriptionGroupRecord(subscriptions, selector, "--subscription-group-id")
		if err != nil {
			return fmt.Errorf("subscription group lookup for app %q failed: %w", appID, WithReviewSelectorDiagnostic(err, "--subscription-group-id"))
		}
		groupID := strings.TrimSpace(selectedGroup.GroupID)
		groupIncluded := false
		var missing []string
		for _, sub := range FindReviewSubscriptionRecordsByGroup(subscriptions, groupID) {
			included, submittable, err := subscriptionInOpenSubmission(sub.ID)
			if err != nil {
				return err
			}
			if included {
				groupIncluded = true
			} else if submittable && !strings.EqualFold(sub.State, "MISSING_METADATA") {
				missing = append(missing, strconv.Quote(sub.ID))
			}
		}
		if groupIncluded && len(missing) > 0 {
			return reviewSubmissionConflict(
				fmt.Errorf(
					"version %s is already in review submission %s (%s), which holds subscription group %q without subscription %s; cancel it with `asc submit cancel --version-id %q --confirm` before resubmitting with those subscriptions",
					versionID, open.id, open.state, groupID, strings.Join(missing, ", "), versionID,
				),
				"--subscription-group-id",
			)
		}
		if !groupIncluded {
			return reviewSubmissionConflict(
				fmt.Errorf(
					"version %s is already in review submission %s (%s), which does not include subscription group %q; cancel it with `asc submit cancel --version-id %q --confirm` before resubmitting with those subscriptions",
					versionID, open.id, open.state, groupID, versionID,
				),
				"--subscription-group-id",
			)
		}
	}

	return nil
}
