package testflight

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// betaTesterAddConflictOutcome is what the read-back after a 409 on
// POST /v1/betaTesters found. Apple answers "Tester(s) cannot be assigned"
// both when the email is already a tester in a requested group and when the
// tester cannot join a group at all, so only the read-back can tell them apart.
type betaTesterAddConflictOutcome struct {
	tester        *asc.BetaTesterResponse
	addedGroupIDs []string
	addedBuildIDs []string
	// internalGroups names the requested internal groups when the email is not
	// a tester of the app yet.
	internalGroups []string
	// pendingInvitation is the email's open App Store Connect team invitation,
	// when internalGroups is set and one exists.
	pendingInvitation *asc.Resource[asc.UserInvitationAttributes]
}

// resolveBetaTesterAddConflict reads the selected apps' exact-email tester after a
// 409 on create. When one exists, it adds whatever requested groups and builds
// the tester is still missing, so the end state is the one the caller asked
// for. It returns a nil tester when no tester with this email exists, so the
// caller keeps the original conflict.
func resolveBetaTesterAddConflict(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	appIDs []string,
	email string,
	groupIDs, buildIDs []string,
) (*betaTesterAddConflictOutcome, error) {
	var fields []string
	if len(groupIDs) == 0 {
		fields = []string{"email", "state"}
	}
	testers, err := fetchExistingTestersByEmail(ctx, d, client, appIDs, []betaTestersCSVRow{{email: email}}, fields...)
	if err != nil {
		return nil, fmt.Errorf("look up tester %q: %w", email, err)
	}
	tester := testers[strings.ToLower(strings.TrimSpace(email))]
	if tester == nil {
		internal, err := internalBetaGroupNames(ctx, d, client, groupIDs)
		if err != nil {
			return nil, err
		}
		outcome := &betaTesterAddConflictOutcome{internalGroups: internal}
		if len(internal) > 0 {
			outcome.pendingInvitation, _ = pendingTeamInvitation(ctx, d, client, email)
		}
		return outcome, nil
	}
	return reconcileBetaTesterRelationships(ctx, d, client, tester, groupIDs, buildIDs)
}

func reconcileBetaTesterRelationships(ctx context.Context, d *shared.Deps, client *asc.Client, tester *asc.BetaTesterResponse, groupIDs, buildIDs []string) (*betaTesterAddConflictOutcome, error) {
	testerID := strings.TrimSpace(tester.Data.ID)

	missingGroups, err := missingBetaTesterGroups(ctx, d, client, testerID, groupIDs)
	if err != nil {
		return nil, fmt.Errorf("read groups of tester %s: %w", testerID, err)
	}
	var missingBuilds []string
	for _, buildID := range uniqueSortedStrings(buildIDs) {
		missing, err := missingBetaTesterLinkages(ctx, d, client, []string{testerID}, "/v1/builds/"+url.PathEscape(buildID)+"/relationships/individualTesters", func(ctx context.Context, opts ...asc.LinkagesOption) (*asc.LinkagesResponse, error) {
			return client.GetBuildIndividualTestersRelationships(ctx, buildID, opts...)
		})
		if err != nil {
			return nil, fmt.Errorf("read testers of build %s: %w", buildID, err)
		}
		if len(missing) > 0 {
			missingBuilds = append(missingBuilds, buildID)
		}
	}

	if len(missingGroups) > 0 {
		requestCtx, cancel := d.Timeout(ctx)
		err := client.AddBetaTesterToGroups(requestCtx, testerID, missingGroups)
		cancel()
		if err != nil {
			refusal := fmt.Errorf("tester %s exists; adding it to group(s) %s failed: %w", testerID, strings.Join(missingGroups, ", "), err)
			if !isHTTPConflict(err) {
				return nil, refusal
			}
			return nil, explainGroupRefusal(ctx, d, client, refusal, testerID, tester.Data.Attributes.Email, missingGroups)
		}
	}
	if len(missingBuilds) > 0 {
		requestCtx, cancel := d.Timeout(ctx)
		err := client.AddBuildsToBetaTester(requestCtx, testerID, missingBuilds)
		cancel()
		if err != nil {
			added, doneHint := "", shared.JSONHint("")
			if len(missingGroups) > 0 {
				added = fmt.Sprintf(" added it to group(s) %s, but", strings.Join(missingGroups, ", "))
				doneHint = "The tester was added to the group(s), but attaching the build(s) failed. "
			}
			refusal := fmt.Errorf("tester %s exists;%s adding build(s) %s failed: %w", testerID, added, strings.Join(missingBuilds, ", "), err)
			if explained := explainAllBuildsGroupRefusal(ctx, d, client, refusal, tester.Data.Attributes.Email, groupIDs, missingBuilds, doneHint); explained != nil {
				return nil, explained
			}
			return nil, refusal
		}
	}

	return &betaTesterAddConflictOutcome{
		tester:        tester,
		addedGroupIDs: missingGroups,
		addedBuildIDs: missingBuilds,
	}, nil
}

const internalGroupRefusalHint shared.JSONHint = "GROUP_ID is an internal group, and internal groups take only users of your App Store Connect team who can see this app. Look the person up with `asc users list --email EMAIL`. If they are not on the team, add them to an external group instead."

const (
	notOnTeamHint shared.JSONHint = "GROUP_ID is an internal group, and internal groups take only users of your App Store Connect team. No team user has this email address, so add the person to an external group instead."
	onTeamHint    shared.JSONHint = "GROUP_ID is an internal group. The person is a user of your App Store Connect team, but internal groups take only users who can see this app. `asc users list --email EMAIL` shows whether they see all apps; if not, add --visible-app APP_ID to check this one."
)

// explainGroupRefusal explains a refused group add. For an internal group it
// says who the group takes and, when the address is known, whether that person
// is on the team or has an open team invitation. For external groups it adds
// the tester's state. testerID and email may be empty when more than one tester
// or none is known. It returns refusal unchanged when a read fails.
func explainGroupRefusal(ctx context.Context, d *shared.Deps, client *asc.Client, refusal error, testerID, email string, groupIDs []string) error {
	internal, err := internalBetaGroupNames(ctx, d, client, groupIDs)
	if err != nil {
		return refusal
	}
	email = strings.TrimSpace(email)
	if testerID != "" && (len(internal) == 0 || email == "") {
		requestCtx, cancel := d.Timeout(ctx)
		tester, err := client.GetBetaTester(requestCtx, testerID)
		cancel()
		if err == nil && tester != nil {
			if state := strings.TrimSpace(string(tester.Data.Attributes.State)); len(internal) == 0 && state != "" {
				return fmt.Errorf("%w (tester %s has state %s)", refusal, testerID, shared.SanitizeTerminal(state))
			}
			email = strings.TrimSpace(tester.Data.Attributes.Email)
		}
	}
	if len(internal) == 0 {
		return refusal
	}
	if email != "" {
		invitation, inviteErr := pendingTeamInvitation(ctx, d, client, email)
		if invitation != nil {
			return unacceptedTeamInvitationRefusal(refusal, email, internal, invitation)
		}
		// Without the invitations, someone who is not on the team may still have one to accept.
		if onTeam, err := isTeamUser(ctx, d, client, email); err == nil && (onTeam || inviteErr == nil) {
			if !onTeam {
				return shared.WithRecoveryHints(refusal,
					fmt.Sprintf("%s is an internal group, and internal groups take only users of your App Store Connect team. No team user has the email %s, so add the person to an external group instead.",
						strings.Join(internal, ", "), email),
					notOnTeamHint)
			}
			return shared.WithRecoveryHints(refusal,
				fmt.Sprintf("%s is an internal group. %s is a user of your App Store Connect team, but internal groups take only users who can see this app. asc users list --email %s shows whether they see all apps; if not, add --visible-app APP_ID to check this one.",
					strings.Join(internal, ", "), email, shared.ShellQuoteFlagValueOr(email, "EMAIL")),
				onTeamHint)
		}
	}
	lookupEmail := "EMAIL"
	if email != "" {
		lookupEmail = shared.ShellQuoteFlagValueOr(email, "EMAIL")
	}
	return shared.WithRecoveryHints(
		refusal,
		fmt.Sprintf("%s is an internal group, and internal groups take only users of your App Store Connect team who can see this app. Look the person up with asc users list --email %s. If they are not on the team, add them to an external group instead.",
			strings.Join(internal, ", "), lookupEmail),
		internalGroupRefusalHint,
	)
}

// explainAllBuildsGroupRefusal explains a 409 on attaching builds to a tester
// of groupIDs when one of the groups is internal with access to all builds.
// doneHint says for --error-format json what already succeeded. It returns nil when that does not apply or the groups cannot be read.
func explainAllBuildsGroupRefusal(ctx context.Context, d *shared.Deps, client *asc.Client, refusal error, email string, groupIDs, buildIDs []string, doneHint shared.JSONHint) error {
	if !isHTTPConflict(refusal) {
		return nil
	}
	for _, groupID := range groupIDs {
		requestCtx, cancel := d.Timeout(ctx)
		group, err := client.GetBetaGroup(requestCtx, groupID)
		cancel()
		if err != nil {
			return nil
		}
		if !group.Data.Attributes.IsInternalGroup || !group.Data.Attributes.HasAccessToAllBuilds {
			continue
		}
		buildID := "BUILD_ID"
		if len(buildIDs) == 1 {
			buildID = buildIDs[0]
		}
		return shared.WithRecoveryHints(
			refusal,
			fmt.Sprintf("%s is in internal group %q (%s), which has access to all builds, so --build-id is not needed. The group gets every build by itself, except Xcode Cloud builds; add one of those to the group with asc builds add-groups --build-id %q --group %q.",
				strings.TrimSpace(email), strings.TrimSpace(group.Data.Attributes.Name), groupID, buildID, groupID),
			doneHint+"The tester is in an internal group with access to all builds, so --build-id is not needed. The group gets every build by itself, except Xcode Cloud builds; add one of those to the group with asc builds add-groups --build-id BUILD_ID --group GROUP_ID.",
		)
	}
	return nil
}

// unacceptedTeamInvitationRefusal says that email joins internalGroups once
// the person accepts invitation, and how to check it.
func unacceptedTeamInvitationRefusal(refusal error, email string, internalGroups []string, invitation *asc.Resource[asc.UserInvitationAttributes]) error {
	invitationID := strings.TrimSpace(invitation.ID)
	expires := ""
	if expirationDate := strings.TrimSpace(invitation.Attributes.ExpirationDate); expirationDate != "" {
		expires = " (it expires " + expirationDate + ")"
	}
	return shared.WithRecoveryHints(
		refusal,
		fmt.Sprintf("%s has not accepted App Store Connect team invitation %s yet%s, and %s is an internal group: internal groups take only team users, so the person joins once they accept it. Run this command again after they accept; check the invitation with asc users invites view --id %q.",
			email, invitationID, expires, strings.Join(internalGroups, ", "), invitationID),
		"The person has not accepted their App Store Connect team invitation yet, and an internal TestFlight group accepts only team users. Run this command again after they accept; check the invitation with asc users invites view --id INVITATION_ID.",
	)
}

// missingBetaTesterGroups returns the groupIDs the tester is not in yet.
func missingBetaTesterGroups(ctx context.Context, d *shared.Deps, client *asc.Client, testerID string, groupIDs []string) ([]string, error) {
	return missingBetaTesterLinkages(ctx, d, client, groupIDs, "/v1/betaTesters/"+url.PathEscape(testerID)+"/relationships/betaGroups", func(ctx context.Context, opts ...asc.LinkagesOption) (*asc.LinkagesResponse, error) {
		return client.GetBetaTesterBetaGroupsRelationships(ctx, testerID, opts...)
	})
}

// missingBetaTesterLinkages returns the requested IDs the tester's
// relationship does not hold yet, reading every page.
func missingBetaTesterLinkages(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	requested []string,
	collectionPath string,
	read func(context.Context, ...asc.LinkagesOption) (*asc.LinkagesResponse, error),
) ([]string, error) {
	if len(requested) == 0 {
		return nil, nil
	}
	requestCtx, cancel := d.Timeout(ctx)
	first, err := read(requestCtx, asc.Limit[asc.LinkagesOption](200))
	cancel()
	if err != nil {
		return nil, err
	}
	all, err := asc.PaginateAll(ctx, first, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		canonical, err := client.ValidateNoRedirectReadContinuation(ctx, nextURL, collectionPath)
		if err != nil {
			return nil, err
		}
		return read(requestCtx, asc.NextURL[asc.LinkagesOption](canonical))
	})
	if err != nil {
		return nil, err
	}
	linkages, ok := all.(*asc.LinkagesResponse)
	if !ok || linkages == nil {
		return nil, fmt.Errorf("unexpected relationship response type")
	}
	present := make(map[string]struct{}, len(linkages.Data))
	for _, linkage := range linkages.Data {
		present[strings.TrimSpace(linkage.ID)] = struct{}{}
	}
	var missing []string
	for _, id := range uniqueSortedStrings(requested) {
		if _, ok := present[id]; !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// internalBetaGroupNames returns the names of the requested groups that are
// internal. Internal groups only take users of the App Store Connect team, so
// an email that is not a team user cannot join one.
func internalBetaGroupNames(ctx context.Context, d *shared.Deps, client *asc.Client, groupIDs []string) ([]string, error) {
	var names []string
	for _, groupID := range groupIDs {
		requestCtx, cancel := d.Timeout(ctx)
		group, err := client.GetBetaGroup(requestCtx, groupID)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("read group %s: %w", groupID, err)
		}
		if group.Data.Attributes.IsInternalGroup {
			names = append(names, fmt.Sprintf("%q (%s)", strings.TrimSpace(group.Data.Attributes.Name), groupID))
		}
	}
	return names, nil
}

// pendingTeamInvitation returns the open team invitation for email, which
// keeps the person out of internal groups until they accept it. It returns
// nil when there is none, and an error when the invitations cannot be read.
func pendingTeamInvitation(ctx context.Context, d *shared.Deps, client *asc.Client, email string) (*asc.Resource[asc.UserInvitationAttributes], error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	first, err := client.GetUserInvitations(requestCtx, asc.Limit[asc.UserInvitationsOption](200))
	if err != nil {
		return nil, err
	}
	all, err := asc.PaginateAll(requestCtx, first, func(ctx context.Context, next string) (asc.PaginatedResponse, error) {
		boundNext, err := shared.BindCollectionNextURL(ctx, client, next, "/v1/userInvitations", nil)
		if err != nil {
			return nil, err
		}
		return client.GetUserInvitations(ctx, asc.NextURL[asc.UserInvitationsOption](boundNext))
	})
	if err != nil {
		return nil, err
	}
	invitations, ok := all.(*asc.UserInvitationsResponse)
	if !ok || invitations == nil {
		return nil, errors.New("the user invitations response was empty")
	}
	for i := range invitations.Data {
		if strings.EqualFold(strings.TrimSpace(invitations.Data[i].Attributes.Email), email) {
			return &invitations.Data[i], nil
		}
	}
	return nil, nil
}

// isTeamUser reports whether email belongs to a user of the App Store Connect team.
func isTeamUser(ctx context.Context, d *shared.Deps, client *asc.Client, email string) (bool, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	users, err := client.GetUsers(requestCtx, asc.WithUsersEmail(email))
	if err != nil {
		return false, err
	}
	for _, user := range users.Data {
		if strings.EqualFold(strings.TrimSpace(user.Attributes.Username), email) {
			return true, nil
		}
	}
	return false, nil
}

// newTesterInternalGroupRefusal explains why App Store Connect will refuse to
// create email as a tester in groupIDs: internal groups take only existing App
// Store Connect users. It returns "" when no group is internal, when the email
// belongs to a team user, or when the key may not read team users, which leaves
// the decision to the write.
func newTesterInternalGroupRefusal(ctx context.Context, d *shared.Deps, client *asc.Client, resolver *betaGroupResolver, appID, email string, groupIDs []string) (string, error) {
	if resolver == nil {
		return "", nil
	}
	var internal []string
	for _, id := range groupIDs {
		if resolver.internalByID[id] {
			internal = append(internal, fmt.Sprintf("%q (%s)", resolver.byID[id], id))
		}
	}
	if len(internal) == 0 {
		return "", nil
	}
	onTeam, err := isTeamUser(ctx, d, client, email)
	if errors.Is(err, asc.ErrForbidden) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("look up team user %q: %w", email, err)
	}
	if onTeam {
		return "", nil
	}
	return fmt.Sprintf("%s is not a tester of app %s or a user of your App Store Connect team, and %s is an internal group: internal groups take only App Store Connect users. Put the person in an external group instead; inviting them to the team (asc users invite) gives them a team role, which the Account Holder or an Admin decides.",
		email, appID, strings.Join(internal, ", ")), nil
}

// reportBetaTesterAddConflict writes what the read-back changed to stderr.
func reportBetaTesterAddConflict(d *shared.Deps, email string, outcome *betaTesterAddConflictOutcome) {
	testerID := outcome.tester.Data.ID
	if len(outcome.addedGroupIDs) == 0 && len(outcome.addedBuildIDs) == 0 {
		fmt.Fprintf(d.IO.ErrOut, "testers add: %s is already tester %s in every requested group and build; left unchanged\n", email, testerID)
		return
	}
	var added []string
	if len(outcome.addedGroupIDs) > 0 {
		added = append(added, "group(s) "+strings.Join(outcome.addedGroupIDs, ", "))
	}
	if len(outcome.addedBuildIDs) > 0 {
		added = append(added, "build(s) "+strings.Join(outcome.addedBuildIDs, ", "))
	}
	fmt.Fprintf(d.IO.ErrOut, "testers add: %s is already tester %s; added it to %s\n", email, testerID, strings.Join(added, " and "))
}
