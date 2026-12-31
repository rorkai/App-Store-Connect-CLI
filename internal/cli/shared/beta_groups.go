package shared

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type betaGroupsClient interface {
	scopedContinuationClient
	GetBetaGroups(ctx context.Context, appID string, opts ...asc.BetaGroupsOption) (*asc.BetaGroupsResponse, error)
}

type buildBetaGroupsMutationClient interface {
	AddBetaGroupsToBuildWithNotify(ctx context.Context, buildID string, groupIDs []string, notify bool) (asc.BuildBetaGroupsNotificationAction, error)
}

// ResolvedBetaGroup captures the canonical ID and metadata for a beta group.
type ResolvedBetaGroup struct {
	ID                   string
	Name                 string
	IsInternalGroup      bool
	HasAccessToAllBuilds bool
	PublicLinkEnabled    bool
}

func (g ResolvedBetaGroup) NameForDisplay() string {
	name := strings.TrimSpace(g.Name)
	if name != "" {
		return name
	}
	return g.ID
}

// ResolveBetaGroupsOptions controls beta-group name resolution behavior.
type ResolveBetaGroupsOptions struct {
	SkipInternal            bool
	IncludeSkipInternalHint bool
	// ExistingOnly is for removals and filters. An empty part of a list is refused unless
	// the rest are group IDs, and a not-found error does not suggest a new
	// group.
	ExistingOnly bool
}

// AddBuildBetaGroupsOptions controls how resolved groups are assigned to a build.
type AddBuildBetaGroupsOptions struct {
	SkipInternal              bool
	SkipInternalWithAllBuilds bool
	Notify                    bool
}

// AddBuildBetaGroupsResult reports the final add/skipped group sets.
type AddBuildBetaGroupsResult struct {
	AddedGroupIDs                  []string
	SkippedInternalGroups          []ResolvedBetaGroup
	SkippedInternalAllBuildsGroups []ResolvedBetaGroup
	NotificationAction             asc.BuildBetaGroupsNotificationAction
}

// ResolveBetaGroups lists an app's beta groups and resolves a raw --group
// value. A value that exactly matches one group ID or name is used as-is, even
// when it contains commas; otherwise the value is treated as a comma-separated
// list of group names or IDs.
func ResolveBetaGroups(ctx context.Context, client betaGroupsClient, appID, rawGroups string, opts ResolveBetaGroupsOptions) ([]ResolvedBetaGroup, error) {
	groups := SplitCSV(rawGroups)
	page, err := client.GetBetaGroups(ctx, appID, asc.Limit[asc.BetaGroupsOption](200))
	if err == nil {
		err = validateBetaGroupPage(page)
	}
	if err == nil && !betaGroupPageContainsAllIDs(page, groups) {
		page, err = paginateBetaGroups(ctx, client, appID, page)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list beta groups: %w", err)
	}
	if strings.Contains(rawGroups, ",") {
		resolved, err := resolveBetaGroupsFromList([]string{strings.TrimSpace(rawGroups)}, page, opts, appID)
		if diagnostic, ok := DiagnosticFromError(err); !ok || diagnostic.Code != DiagnosticResourceNotFound {
			return resolved, err
		}
		if opts.ExistingOnly && len(groups) != strings.Count(rawGroups, ",")+1 && !betaGroupPageContainsAllIDs(page, groups) {
			return nil, WithDiagnostic(NewValidationError(fmt.Errorf("no beta group is named %q, and as a list it has an empty part; pass group names or IDs separated by single commas", strings.TrimSpace(rawGroups))), DiagnosticInvalidInput, "--group")
		}
	}
	return resolveBetaGroupsFromList(groups, page, opts, appID)
}

// maxListedBetaGroups bounds how many of the app's groups a not-found error
// lists.
const maxListedBetaGroups = 10

// betaGroupNotFoundError says which app was searched and which groups it has,
// so a name typo, a group of another app, or a group that does not exist yet
// can be told apart from the message alone.
func betaGroupNotFoundError(group, appID string, groups []asc.Resource[asc.BetaGroupAttributes], existingOnly bool) error {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return fmt.Errorf("beta group %q not found", group)
	}
	if len(groups) == 0 {
		if existingOnly {
			return fmt.Errorf("beta group %q not found: app %s has no beta groups", group, appID)
		}
		return fmt.Errorf("beta group %q not found: app %s has no beta groups. Create one with: asc testflight groups create --app %q --name \"NAME\"", group, appID, appID)
	}
	listed := make([]string, 0, min(len(groups), maxListedBetaGroups))
	for _, item := range groups[:min(len(groups), maxListedBetaGroups)] {
		kind := "external"
		if item.Attributes.IsInternalGroup {
			kind = "internal"
		}
		listed = append(listed, fmt.Sprintf("%q (%s, %s)", strings.TrimSpace(item.Attributes.Name), strings.TrimSpace(item.ID), kind))
	}
	more := ""
	if len(groups) > maxListedBetaGroups {
		more = fmt.Sprintf(", and %d more (asc testflight groups list --app %q)", len(groups)-maxListedBetaGroups, appID)
	}
	message := fmt.Sprintf("beta group %q not found in app %s. Its groups: %s%s. Pass one of those names or IDs", group, appID, strings.Join(listed, ", "), more)
	if !existingOnly {
		message += fmt.Sprintf(", or create the group with: asc testflight groups create --app %q --name \"NAME\"", appID)
	}
	return errors.New(message)
}

// A name must still be checked against the full list for ambiguity.
func betaGroupPageContainsAllIDs(page *asc.BetaGroupsResponse, selectors []string) bool {
	if page == nil {
		return false
	}
	ids := make(map[string]struct{}, len(page.Data))
	for _, group := range page.Data {
		ids[strings.TrimSpace(group.ID)] = struct{}{}
	}
	for _, selector := range selectors {
		if id := strings.TrimSpace(selector); id != "" {
			if _, found := ids[id]; !found {
				return false
			}
		}
	}
	return true
}

// NormalizeBetaGroupName collapses every Unicode space run to one ASCII space.
// App Store Connect names each app's default internal group with a
// non-breaking space, which users cannot type. Resolvers try exact names first
// and fall back to normalized names.
func NormalizeBetaGroupName(name string) string {
	return strings.Join(strings.Fields(name), " ")
}

// ResolveBetaGroupsFromList resolves IDs or names against a provided beta-groups payload.
func ResolveBetaGroupsFromList(inputGroups []string, groups *asc.BetaGroupsResponse, opts ResolveBetaGroupsOptions) ([]ResolvedBetaGroup, error) {
	return resolveBetaGroupsFromList(inputGroups, groups, opts, "")
}

// resolveBetaGroupsFromList is ResolveBetaGroupsFromList with the ID of the
// app whose groups were listed; a not-found error then names that app and its
// groups.
func resolveBetaGroupsFromList(inputGroups []string, groups *asc.BetaGroupsResponse, opts ResolveBetaGroupsOptions, appID string) ([]ResolvedBetaGroup, error) {
	if groups == nil {
		return nil, fmt.Errorf("no beta groups returned for app")
	}

	groupIDs := make(map[string]struct{}, len(groups.Data))
	groupNameToIDs := make(map[string][]string)
	normalizedNameToIDs := make(map[string][]string)
	groupInternal := make(map[string]bool, len(groups.Data))
	groupsByID := make(map[string]asc.Resource[asc.BetaGroupAttributes], len(groups.Data))
	for _, item := range groups.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		groupIDs[id] = struct{}{}
		groupInternal[id] = item.Attributes.IsInternalGroup
		groupsByID[id] = item

		name := strings.TrimSpace(item.Attributes.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if !slices.Contains(groupNameToIDs[key], id) {
			groupNameToIDs[key] = append(groupNameToIDs[key], id)
		}
		normalizedKey := strings.ToLower(NormalizeBetaGroupName(name))
		if !slices.Contains(normalizedNameToIDs[normalizedKey], id) {
			normalizedNameToIDs[normalizedKey] = append(normalizedNameToIDs[normalizedKey], id)
		}
	}

	resolvedIDs := make([]string, 0, len(inputGroups))
	seen := make(map[string]struct{}, len(inputGroups))
	for _, raw := range inputGroups {
		group := strings.TrimSpace(raw)
		if group == "" {
			continue
		}

		resolvedID := ""
		if _, ok := groupIDs[group]; ok {
			resolvedID = group
		} else {
			matches := groupNameToIDs[strings.ToLower(group)]
			if len(matches) == 0 {
				matches = normalizedNameToIDs[strings.ToLower(NormalizeBetaGroupName(group))]
			}
			switch len(matches) {
			case 0:
				return nil, WithDiagnostic(NewValidationError(NewErrorWithCause(betaGroupNotFoundError(group, appID, groups.Data, opts.ExistingOnly), asc.ErrNotFound)), DiagnosticResourceNotFound, "--group")
			case 1:
				resolvedID = matches[0]
			default:
				externalMatches := filterExternalGroupIDs(matches, groupInternal)
				if opts.SkipInternal && len(externalMatches) == 1 {
					resolvedID = externalMatches[0]
					break
				}

				hint := ""
				if opts.IncludeSkipInternalHint && !opts.SkipInternal && len(externalMatches) == 1 && len(externalMatches) < len(matches) {
					hint = "Or pass --skip-internal to exclude internal groups."
				}
				return nil, ambiguousBetaGroupError(group, matches, groupsByID, hint)
			}
		}

		if _, ok := seen[resolvedID]; ok {
			continue
		}
		seen[resolvedID] = struct{}{}
		resolvedIDs = append(resolvedIDs, resolvedID)
	}

	if len(resolvedIDs) == 0 {
		return nil, fmt.Errorf("at least one beta group is %w", inputerror.ErrRequired)
	}

	resolvedGroups := make([]ResolvedBetaGroup, 0, len(resolvedIDs))
	for _, resolvedID := range resolvedIDs {
		group, ok := groupsByID[resolvedID]
		if !ok {
			return nil, fmt.Errorf("resolved beta group %q not found in app group list", resolvedID)
		}
		resolvedGroups = append(resolvedGroups, ResolvedBetaGroup{
			ID:                   resolvedID,
			Name:                 strings.TrimSpace(group.Attributes.Name),
			IsInternalGroup:      group.Attributes.IsInternalGroup,
			HasAccessToAllBuilds: group.Attributes.HasAccessToAllBuilds,
			PublicLinkEnabled:    group.Attributes.PublicLinkEnabled,
		})
	}

	return resolvedGroups, nil
}

// AddBuildBetaGroups applies resolved beta groups to a build, optionally skipping internal groups.
func AddBuildBetaGroups(ctx context.Context, client buildBetaGroupsMutationClient, buildID string, groups []ResolvedBetaGroup, opts AddBuildBetaGroupsOptions) (*AddBuildBetaGroupsResult, error) {
	plan := PlanBuildBetaGroupAssignment(groups, opts)
	groupIDsToAdd := plan.GroupIDsToAdd()

	if len(groupIDsToAdd) == 0 {
		return &AddBuildBetaGroupsResult{
			AddedGroupIDs:                  []string{},
			SkippedInternalGroups:          plan.SkippedInternalGroups,
			SkippedInternalAllBuildsGroups: plan.SkippedInternalAllBuildsGroups,
			NotificationAction:             asc.BuildBetaGroupsNotificationActionNone,
		}, nil
	}

	for _, groupID := range groupIDsToAdd {
		if err := ValidateBetaGroupRequestID(groupID); err != nil {
			return nil, err
		}
	}

	notificationAction, err := client.AddBetaGroupsToBuildWithNotify(ctx, buildID, groupIDsToAdd, opts.Notify)
	if err != nil {
		return nil, err
	}

	return &AddBuildBetaGroupsResult{
		AddedGroupIDs:                  groupIDsToAdd,
		SkippedInternalGroups:          plan.SkippedInternalGroups,
		SkippedInternalAllBuildsGroups: plan.SkippedInternalAllBuildsGroups,
		NotificationAction:             notificationAction,
	}, nil
}

// IsInternalGroupRefusal reports whether err is Apple's 422 for a request that
// includes an internal group with access to all builds. Every entry has to say
// so, because another cause means that the build may not reach the group.
func IsInternalGroupRefusal(err error) bool {
	if _, partial := errors.AsType[*asc.BuildBetaGroupsPartialError](err); partial {
		return false
	}
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusUnprocessableEntity || len(apiErr.Entries) == 0 {
		return false
	}
	return !slices.ContainsFunc(apiErr.Entries, func(entry asc.APIErrorEntry) bool {
		text := strings.ToLower(entry.Title + " " + entry.Detail)
		return !strings.Contains(text, "cannot be assigned to this internal group") && !strings.Contains(text, "cannot add internal group to a build")
	})
}

// NoteInternalGroupCovered says why a refused internal group needs no build.
func NoteInternalGroupCovered(stderr io.Writer, group ResolvedBetaGroup) {
	fmt.Fprintf(stderr, "Internal group %q (%s) has access to all builds, so App Store Connect adds builds to it automatically\n",
		group.NameForDisplay(), SanitizeTerminal(group.ID))
}

// NoteBetaGroupsWithoutTesters prints a note for each group that has no
// testers. People can still join through a public link, so such a group is
// skipped. A group whose testers cannot be read gets no note.
func NoteBetaGroupsWithoutTesters(ctx context.Context, d *Deps, client *asc.Client, appID string, groups []ResolvedBetaGroup) {
	ctx, cancel := ContextWithTimeoutDuration(ctx, 5*time.Second)
	defer cancel()
	for _, group := range groups {
		if group.PublicLinkEnabled || ValidateBetaGroupRequestID(group.ID) != nil {
			continue
		}
		testers, err := client.GetBetaGroupBetaTestersRelationships(ctx, group.ID, asc.Limit[asc.LinkagesOption](1))
		if err != nil || testers.Data == nil || len(testers.Data) > 0 {
			continue
		}
		internalOnly := ""
		if group.IsInternalGroup {
			internalOnly = " (only members of your App Store Connect team can join an internal group)"
		}
		fmt.Fprintf(d.IO.ErrOut, "Note: group %q has no testers, so nobody can install the build through it. Add one with asc testflight testers add --app %q --email EMAIL --group %q%s\n",
			group.NameForDisplay(), appID, group.ID, internalOnly)
	}
}

// ListAllBetaGroups fetches and paginates all beta groups for an app.
func ListAllBetaGroups(ctx context.Context, client betaGroupsClient, appID string) (*asc.BetaGroupsResponse, error) {
	firstPage, err := client.GetBetaGroups(ctx, appID, asc.Limit[asc.BetaGroupsOption](200))
	if err != nil {
		return nil, err
	}
	return paginateBetaGroups(ctx, client, appID, firstPage)
}

func paginateBetaGroups(ctx context.Context, client betaGroupsClient, appID string, firstPage *asc.BetaGroupsResponse) (*asc.BetaGroupsResponse, error) {
	if err := validateBetaGroupPage(firstPage); err != nil {
		return nil, err
	}
	if firstPage == nil || firstPage.Links.Next == "" {
		return firstPage, nil
	}

	paginated, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		boundNext, err := BindCollectionNextURL(ctx, client, nextURL, "/v1/apps/"+appID+"/betaGroups", nil)
		if err != nil {
			return nil, err
		}
		page, err := client.GetBetaGroups(ctx, appID, asc.NextURL[asc.BetaGroupsOption](boundNext))
		if err == nil {
			err = validateBetaGroupPage(page)
		}
		return page, err
	})
	if err != nil {
		return nil, err
	}

	allGroups, ok := paginated.(*asc.BetaGroupsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected beta groups pagination type %T", paginated)
	}
	return allGroups, nil
}

func filterExternalGroupIDs(matchIDs []string, internalByID map[string]bool) []string {
	external := make([]string, 0, len(matchIDs))
	for _, id := range matchIDs {
		if !internalByID[id] {
			external = append(external, id)
		}
	}
	return external
}

func ambiguousBetaGroupError(name string, matchIDs []string, groupsByID map[string]asc.Resource[asc.BetaGroupAttributes], hint string) error {
	candidates := make([]AmbiguousCandidate, 0, len(matchIDs))
	for _, id := range matchIDs {
		group := groupsByID[id]
		kind := "external"
		if group.Attributes.IsInternalGroup {
			kind = "internal"
		}
		candidates = append(candidates, AmbiguousCandidate{
			ID:    id,
			Label: strings.TrimSpace(group.Attributes.Name),
			Extra: kind,
		})
	}
	return &AmbiguousSelectionError{
		Kind:        "beta group",
		Description: fmt.Sprintf("%q", name),
		Flag:        "--group",
		Candidates:  candidates,
		Hint:        hint,
	}
}

func validateBetaGroupPage(page *asc.BetaGroupsResponse) error {
	if page == nil || page.Data == nil {
		return fmt.Errorf("missing beta groups response data")
	}
	for _, group := range page.Data {
		if group.Type != "betaGroups" || strings.TrimSpace(group.ID) == "" {
			return fmt.Errorf("invalid beta group resource identity")
		}
	}
	return nil
}

// ValidateBetaGroupRequestID checks a selected beta group ID before a scoped request.
func ValidateBetaGroupRequestID(id string) error {
	if id == "" || id != strings.TrimSpace(id) || id == "." || id == ".." || url.PathEscape(id) != id {
		return fmt.Errorf("invalid beta group ID for request")
	}
	return nil
}
