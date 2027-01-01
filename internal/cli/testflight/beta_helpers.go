package testflight

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

var errBetaTesterNotFound = errors.New("beta tester not found")

// parseCreateRelationshipIDs reads a create command's relationship flag. A
// provided flag with no IDs is a usage error, so it is never dropped silently.
func parseCreateRelationshipIDs(d *shared.Deps, value *shared.OnceCSVValue, flagName string) ([]string, error) {
	ids := shared.SplitUniqueCSV(value.String())
	if value.Provided() && len(ids) == 0 {
		fmt.Fprintf(d.IO.ErrOut, "Error: %s must include at least one ID\n", flagName)
		return nil, shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticInvalidInput, flagName)
	}
	return ids, nil
}

// lookupAppID resolves a bundle ID to the app's ID. Any other value is returned
// without a request.
func lookupAppID(ctx context.Context, d *shared.Deps, client *asc.Client, app string) (string, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	return shared.ResolveAppBundleIDSelector(requestCtx, client, app)
}

// lookupAppIDs is lookupAppID for a value that may be a comma-separated list.
func lookupAppIDs(ctx context.Context, d *shared.Deps, client *asc.Client, apps string) (string, error) {
	values := shared.SplitCSV(apps)
	if len(values) == 0 {
		return apps, nil
	}
	for i, app := range values {
		id, err := lookupAppID(ctx, d, client, app)
		if err != nil {
			return "", err
		}
		values[i] = id
	}
	return strings.Join(values, ","), nil
}

func resolveBetaGroupID(ctx context.Context, client *asc.Client, appID, group string) (string, error) {
	ids, err := resolveBetaGroupIDs(ctx, client, appID, group)
	if err != nil {
		return "", err
	}
	if len(ids) != 1 {
		return "", fmt.Errorf("expected a single beta group, got %d from %q", len(ids), group)
	}
	return ids[0], nil
}

// resolveBetaGroupIDs resolves a raw --group value against a single beta-groups
// fetch. A value that exactly matches one group ID or name is used as-is, even
// when it contains commas; otherwise the value is treated as a comma-separated
// list of group names or IDs.
func resolveBetaGroupIDs(ctx context.Context, client *asc.Client, appID, rawGroups string) ([]string, error) {
	if strings.TrimSpace(rawGroups) == "" {
		return nil, fmt.Errorf("beta group name is %w", inputerror.ErrRequired)
	}

	groups, err := client.GetBetaGroups(ctx, appID, asc.Limit[asc.BetaGroupsOption](200))
	if err != nil {
		return nil, err
	}
	var nextGuard asc.NextPageGuard
	for groups.Links.Next != "" {
		if nextGuard.Repeats(groups.Links.Next) {
			return nil, asc.ErrRepeatedPaginationURL
		}
		canonical, err := client.ValidateNoRedirectReadContinuation(ctx, groups.Links.Next, "/v1/apps/"+url.PathEscape(appID)+"/betaGroups")
		if err != nil {
			return nil, err
		}
		page, err := client.GetBetaGroups(ctx, appID, asc.NextURL[asc.BetaGroupsOption](canonical))
		if err != nil {
			return nil, err
		}
		groups.Data = append(groups.Data, page.Data...)
		groups.Links.Next = page.Links.Next
	}

	return matchBetaGroupIDs(groups, rawGroups)
}

func matchBetaGroupIDs(groups *asc.BetaGroupsResponse, rawGroups string) ([]string, error) {
	id, err := matchBetaGroupID(groups, strings.TrimSpace(rawGroups))
	if err == nil {
		return []string{id}, nil
	}
	if !errors.Is(err, errBetaGroupNotFound) {
		return nil, err
	}

	tokens := strings.Split(rawGroups, ",")
	if len(tokens) == 1 {
		return nil, err
	}

	ids := make([]string, 0, len(tokens))
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if token == "" {
			return nil, emptyGroupNameError(rawGroups)
		}
		id, err := matchBetaGroupID(groups, token)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

var errBetaGroupNotFound = errors.New("not found")

var errEmptyBetaGroupName = errors.New("empty group name")

func emptyGroupNameError(rawGroups string) error {
	return shared.WithDiagnostic(fmt.Errorf("%w in --group value %q", errEmptyBetaGroupName, rawGroups), shared.DiagnosticInvalidInput, "--group")
}

// groupFlagError reports an empty name in --group as invalid usage. It is
// found only after the group lookup, because a group name may contain commas.
func groupFlagError(d *shared.Deps, command string, err error) error {
	if errors.Is(err, errEmptyBetaGroupName) {
		return d.UsageErr(err)
	}
	return fmt.Errorf("%s: %w", command, err)
}

func matchBetaGroupID(groups *asc.BetaGroupsResponse, group string) (string, error) {
	for _, item := range groups.Data {
		if item.ID == group {
			return item.ID, nil
		}
	}

	matches := betaGroupNameMatches(groups, group, strings.TrimSpace)
	if len(matches) == 0 {
		matches = betaGroupNameMatches(groups, group, shared.NormalizeBetaGroupName)
	}

	switch len(matches) {
	case 0:
		return "", shared.WithDiagnostic(
			shared.NewValidationError(
				shared.NewErrorWithCause(fmt.Errorf("beta group %q %w", group, errBetaGroupNotFound), asc.ErrNotFound),
			),
			shared.DiagnosticResourceNotFound,
			"--group",
		)
	case 1:
		return matches[0].ID, nil
	default:
		return "", shared.AmbiguousError("beta group", "--group", group, matches)
	}
}

func betaGroupNameMatches(groups *asc.BetaGroupsResponse, group string, normalize func(string) string) []shared.AmbiguousCandidate {
	name := normalize(group)
	matches := make([]shared.AmbiguousCandidate, 0, 1)
	for _, item := range groups.Data {
		if strings.EqualFold(normalize(item.Attributes.Name), name) {
			kind := "external"
			if item.Attributes.IsInternalGroup {
				kind = "internal"
			}
			matches = append(matches, shared.AmbiguousCandidate{ID: strings.TrimSpace(item.ID), Label: strings.TrimSpace(item.Attributes.Name), Extra: kind})
		}
	}
	return matches
}

// requireOneTesterEmail rejects a list of addresses. App Store Connect reads a
// comma in filter[email] as OR and would answer with whichever tester exists.
func requireOneTesterEmail(d *shared.Deps, email string) error {
	if !strings.Contains(email, ",") {
		return nil
	}
	return shared.WithDiagnostic(d.InvalidUsageError("--email takes one address, not a comma-separated list"), shared.DiagnosticInvalidInput, "--email")
}

// requireBetaTesterData refuses a page without a data array. Only an empty array
// says that no tester matches, and commands create the testers they do not find.
func requireBetaTesterData(page *asc.BetaTestersResponse, err error) (*asc.BetaTestersResponse, error) {
	if err == nil && (page == nil || page.Data == nil) {
		return nil, shared.WithDiagnostic(errors.New("the beta testers response has no data, so it does not say which testers exist"), shared.DiagnosticDependencyFailed, "")
	}
	return page, err
}

func findBetaTesterIDByEmail(ctx context.Context, client *asc.Client, appID, email string) (string, error) {
	tester, err := findBetaTesterByEmail(ctx, client, appID, email)
	if err != nil {
		return "", err
	}
	return tester.ID, nil
}

// findBetaTesterByID finds the tester with testerID among the testers of appID.
func findBetaTesterByID(ctx context.Context, client *asc.Client, appID, testerID string) (asc.Resource[asc.BetaTesterAttributes], error) {
	testers, err := client.GetBetaTesters(asc.WithNoRedirectReads(ctx), appID, asc.WithBetaTestersIDs([]string{testerID}))
	if err != nil {
		return asc.Resource[asc.BetaTesterAttributes]{}, err
	}
	if testers == nil || len(testers.Data) != 1 || testers.Data[0].ID != testerID {
		return asc.Resource[asc.BetaTesterAttributes]{}, errBetaTesterNotFound
	}
	return testers.Data[0], nil
}

func findBetaTesterByEmail(ctx context.Context, client *asc.Client, appID, email string) (asc.Resource[asc.BetaTesterAttributes], error) {
	var none asc.Resource[asc.BetaTesterAttributes]
	testers, err := requireBetaTesterData(client.GetBetaTesters(ctx, appID, asc.WithBetaTestersEmail(email)))
	if err != nil {
		return none, err
	}

	pageHasNext := strings.TrimSpace(testers.Links.Next) != ""
	if len(testers.Data) == 0 && !pageHasNext {
		return none, errBetaTesterNotFound
	}
	if len(testers.Data) > 1 || pageHasNext {
		ambiguous := &shared.AmbiguousSelectionError{
			Kind:        "beta tester",
			Description: fmt.Sprintf("email %q", strings.TrimSpace(email)),
			Candidates:  shared.BetaTesterCandidates(testers.Data),
			Hint:        "This command selects testers by --email only; inspect the duplicates with `asc testflight testers view --id <ID>`.",
		}
		if pageHasNext {
			return none, shared.MarkAmbiguousSelectionSample(ambiguous)
		}
		return none, ambiguous
	}

	return testers.Data[0], nil
}
