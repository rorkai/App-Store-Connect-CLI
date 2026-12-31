package builds

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newBuildsAddGroupsCommand returns the builds add-groups subcommand.
func newBuildsAddGroupsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("add-groups", flag.ExitOnError)

	selectors := bindBuildSelectorFlags(d, fs, buildSelectorFlagOptions{})
	groups := shared.BindOnceCSVFlag(fs, "group", "Comma-separated beta group IDs or names")
	shared.BindFlagAlias(fs, "group-id", "group")
	skipInternal := fs.Bool("skip-internal", false, "Skip internal beta groups instead of adding them")
	dryRun := fs.Bool("dry-run", false, "Preview beta group assignment without adding groups")
	submit := fs.Bool("submit", false, "Submit build for beta app review after adding external groups")
	confirm := fs.Bool("confirm", false, "Confirm beta app review submission (required with --submit)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "add-groups",
		ShortUsage: "asc builds add-groups (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION]) --group GROUP_ID[,GROUP_ID...] [--dry-run | --submit --confirm]",
		ShortHelp:  "Add beta groups to a build for TestFlight distribution.",
		LongHelp: `Add beta groups to a build for TestFlight distribution.

Examples:
  asc builds add-groups --build-id "BUILD_ID" --group "GROUP_ID"
  asc builds add-groups --app "123456789" --latest --group "GROUP_ID"
  asc builds add-groups --build-id "BUILD_ID" --group "External Testers"
  asc builds add-groups --build-id "BUILD_ID" --group "GROUP1,GROUP2"
  asc builds add-groups --build-id "BUILD_ID" --group "INTERNAL_ID,EXTERNAL_ID" --skip-internal
  asc builds add-groups --build-id "BUILD_ID" --group "GROUP_ID" --dry-run
  asc builds add-groups --build-id "BUILD_ID" --group "GROUP_ID" --submit --confirm

Use --dry-run to resolve the build and groups and preview the relationship
without adding groups or submitting a review. Any state shown by its
best-effort reads is observational and advisory, and does not predict whether
a later assignment will be accepted.

Normal assignments verify the current build processing and expiry before
sending the relationship request, and stop when an internal group needs a build
whose export compliance is unanswered. Assignments that include an external group
also verify encryption, audience, and beta-review state. With --submit, the
command also stops when another build of the same version is waiting for or in
beta app review, since App Store Connect accepts one submission per version at
a time. If App Store Connect does not provide enough state to prove
readiness, the command stops without sending that request.

External testers can install a build only after beta app review approves it and
the build is released to them: by TestFlight itself when auto-notify is on, else
with asc testflight notifications send. When an external group is added without
--submit, externalBuildState in the JSON output has the build's state, and a note
on stderr names the next command while a step is missing. With --submit, the
JSON output has betaReviewSubmitted, betaReviewSubmissionId and betaReviewState.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := selectors.validateForWrite(fs); err != nil {
				return err
			}

			groupInputs := shared.SplitCSV(groups.String())
			if len(groupInputs) == 0 {
				return d.RequiredFlag("--group")
			}
			if *submit && *dryRun {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(
						d.InvalidUsageError("--submit cannot be used with --dry-run"),
						"Pass --submit --confirm to submit for beta review, or --dry-run to preview without changes, not both.",
					),
					shared.DiagnosticConflictingInput,
					"--dry-run",
				)
			}
			if *submit && !*confirm {
				fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required with --submit")
				return shared.MissingRequiredUsageError("--confirm")
			}
			if *confirm && !*submit {
				fmt.Fprintln(d.IO.ErrOut, "Error: --confirm requires --submit")
				return flag.ErrHelp
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds add-groups: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			buildID, err := selectors.resolveBuildID(requestCtx, client)
			if err != nil {
				return fmt.Errorf("builds add-groups: %w", err)
			}

			resolvedGroups, appID, err := resolveBuildBetaGroups(requestCtx, client, buildID, groups.String(), shared.ResolveBetaGroupsOptions{
				SkipInternal:            *skipInternal,
				IncludeSkipInternalHint: true,
			})
			if err != nil {
				return fmt.Errorf("builds add-groups: %w", err)
			}

			plan := shared.PlanBuildBetaGroupAssignment(resolvedGroups, shared.AddBuildBetaGroupsOptions{
				SkipInternal: *skipInternal,
			})
			if *dryRun {
				return reportBuildBetaGroupAssignmentDryRun(requestCtx, d, client, buildID, plan, output)
			}
			betaDetail, err := d.PreflightBuildBetaGroupAssignment(requestCtx, client, buildID, plan, shared.BuildBetaGroupPreflightOptions{
				OperationName: "builds add-groups",
				Submit:        *submit,
			})
			if err != nil {
				return err
			}

			addOptions := shared.AddBuildBetaGroupsOptions{
				SkipInternal:              *skipInternal,
				SkipInternalWithAllBuilds: true,
			}
			addResult, err := shared.AddBuildBetaGroups(requestCtx, client, buildID, resolvedGroups, addOptions)
			if err != nil {
				return reportBuildBetaGroupAssignmentFailure(requestCtx, d, client, appID, buildID, shared.PlanBuildBetaGroupAssignment(resolvedGroups, addOptions).GroupsToAdd, err)
			}
			alreadyCoveredGroupIDs := []string{}
			if allBuildsGroups := addResult.SkippedInternalAllBuildsGroups; len(allBuildsGroups) > 0 {
				// Apple rejects explicit assignment to an internal group that receives
				// all builds, except for Xcode Cloud builds, which must be added manually.
				allBuildsResult, err := shared.AddBuildBetaGroups(requestCtx, client, buildID, allBuildsGroups, shared.AddBuildBetaGroupsOptions{})
				var apiErr *asc.APIError
				switch {
				case err == nil:
					addResult.AddedGroupIDs = append(addResult.AddedGroupIDs, allBuildsResult.AddedGroupIDs...)
				case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity && rejectsInternalGroup(apiErr):
					for _, group := range allBuildsGroups {
						alreadyCoveredGroupIDs = append(alreadyCoveredGroupIDs, group.ID)
						fmt.Fprintf(
							d.IO.ErrOut,
							"Internal group %q (%s) has access to all builds, so App Store Connect adds builds to it automatically\n",
							group.NameForDisplay(),
							shared.SanitizeTerminal(group.ID),
						)
					}
				default:
					err = reportBuildBetaGroupAssignmentFailure(requestCtx, d, client, appID, buildID, allBuildsGroups, err)
					if len(addResult.AddedGroupIDs) == 0 {
						return err
					}
					var rerun shared.JSONHint = "After resolving the error, rerun the same command; App Store Connect accepts adding a group the build already has."
					if *submit {
						rerun += " The beta app review was not submitted."
					}
					fmt.Fprintf(d.IO.ErrOut, "Beta groups %s were already added to build %s. %s\n",
						shared.SanitizeTerminal(strings.Join(addResult.AddedGroupIDs, ", ")), buildID, rerun)
					return shared.WithJSONRecoveryHint(err, "The other beta groups were already added to the build. "+rerun)
				}
			}

			submissionResult, err := shared.SubmitBuildBetaReviewIfNeeded(requestCtx, client, buildID, resolvedGroups, addResult.AddedGroupIDs, *submit, "builds add-groups")
			if err != nil {
				if hint := shared.CarriedJSONHint(err); hint != "" {
					return shared.WithJSONRecoveryHint(err, "Beta groups were assigned. "+hint)
				}
				return shared.WithJSONRecoveryHint(err, "Beta groups were assigned. Check whether a review submission already exists with asc testflight review submissions list --build-id BUILD_ID. If there is no submission and the build is ready, submit only the review with asc testflight review submit --build-id BUILD_ID --confirm.")
			}

			for _, group := range addResult.SkippedInternalGroups {
				fmt.Fprintf(
					d.IO.ErrOut,
					"Skipped internal group %q (%s) because --skip-internal was set\n",
					group.NameForDisplay(),
					shared.SanitizeTerminal(group.ID),
				)
			}

			if len(addResult.AddedGroupIDs) == 0 && len(alreadyCoveredGroupIDs) == 0 {
				fmt.Fprintf(d.IO.ErrOut, "No groups to add for build %s after applying filters\n", buildID)
			} else if len(addResult.AddedGroupIDs) == 0 {
				fmt.Fprintf(d.IO.ErrOut, "No groups needed adding to build %s\n", buildID)
			} else {
				fmt.Fprintf(d.IO.ErrOut, "Successfully added %d group(s) to build %s\n", len(addResult.AddedGroupIDs), buildID)
			}
			if submissionResult.Message != "" {
				fmt.Fprintln(d.IO.ErrOut, submissionResult.Message)
			}
			shared.NoteBetaGroupsWithoutTesters(requestCtx, d, client, appID, plan.GroupsToAdd)

			result := &asc.BuildBetaGroupsUpdateResult{
				BuildID:                buildID,
				GroupIDs:               addResult.AddedGroupIDs,
				Action:                 "added",
				AlreadyCoveredGroupIDs: alreadyCoveredGroupIDs,
			}
			if *submit {
				result.BetaReviewSubmitted = &submissionResult.Submitted
				result.BetaReviewSubmissionID = submissionResult.SubmissionID
				result.BetaReviewState = submissionResult.ReviewState
			}
			// A submission made here outdates the state read before it.
			if betaDetail != nil && !submissionResult.Submitted {
				result.ExternalBuildState = betaDetail.ExternalBuildState
				shared.NoteExternalTestersWait(d.IO.ErrOut, buildID, *betaDetail)
			} else if betaDetail != nil && !submissionResult.Created {
				shared.NoteApprovedBuildNotReleased(d.IO.ErrOut, buildID, *betaDetail)
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

type resolvedBuildBetaGroup = shared.ResolvedBetaGroup

func resolveBuildBetaGroups(ctx context.Context, client *asc.Client, buildID, groups string, opts shared.ResolveBetaGroupsOptions) ([]resolvedBuildBetaGroup, string, error) {
	buildApp, err := client.GetBuildApp(ctx, buildID)
	if err != nil {
		return nil, "", withBuildIDNotFoundRecovery(fmt.Errorf("failed to resolve app for build %q: %w", buildID, err))
	}
	appID := strings.TrimSpace(buildApp.Data.ID)
	if appID == "" {
		return nil, "", fmt.Errorf("build %q is missing related app ID", buildID)
	}

	resolved, err := shared.ResolveBetaGroups(ctx, client, appID, groups, opts)
	return resolved, appID, err
}

// newBuildsUpdateCommand returns the builds update subcommand.
func newBuildsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("builds update", flag.ExitOnError)

	selectors := bindBuildSelectorFlags(d, fs, buildSelectorFlagOptions{buildIDUsage: "Build ID"})
	shared.BindFlagAlias(fs, "id", "build-id")
	usesNonExemptEncryption := fs.String("uses-non-exempt-encryption", "", "Set encryption compliance: true or false")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc builds update (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION]) --uses-non-exempt-encryption [true|false] [flags]",
		ShortHelp:  "Update build attributes.",
		LongHelp: `Update build attributes such as encryption compliance.

Examples:
  asc builds update --build-id "BUILD_ID" --uses-non-exempt-encryption=false
  asc builds update --app "123456789" --latest --uses-non-exempt-encryption=false
  asc builds update --build-id "BUILD_ID" --uses-non-exempt-encryption=true`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := selectors.validateForWrite(fs); err != nil {
				return err
			}

			trimmedEncryption := strings.TrimSpace(strings.ToLower(*usesNonExemptEncryption))
			if trimmedEncryption == "" {
				return d.UpdateFlagRequired(fs, usesNonExemptEncryption)
			}

			attrs := asc.BuildUpdateAttributes{}
			switch trimmedEncryption {
			case "true":
				v := true
				attrs.UsesNonExemptEncryption = &v
			case "false":
				v := false
				attrs.UsesNonExemptEncryption = &v
			default:
				return d.InvalidUsageError("--uses-non-exempt-encryption must be 'true' or 'false'")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			buildID, err := selectors.resolveBuildID(requestCtx, client)
			if err != nil {
				return fmt.Errorf("builds update: %w", err)
			}

			resp, err := client.UpdateBuild(requestCtx, buildID, attrs)
			if err != nil {
				return fmt.Errorf("builds update: %w", err)
			}

			fmt.Fprintf(d.IO.ErrOut, "Updated build %s\n", buildID)
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newBuildsRemoveGroupsCommand returns the builds remove-groups subcommand.
func newBuildsRemoveGroupsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("remove-groups", flag.ExitOnError)

	selectors := bindBuildSelectorFlags(d, fs, buildSelectorFlagOptions{})
	groups := shared.BindOnceCSVFlag(fs, "group", "Comma-separated beta group IDs or names")
	confirm := fs.Bool("confirm", false, "Confirm removal")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "remove-groups",
		ShortUsage: "asc builds remove-groups (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION]) --group GROUP_ID[,GROUP_ID...] --confirm",
		ShortHelp:  "Remove beta groups from a build.",
		LongHelp: `Remove beta groups from a build.

Examples:
  asc builds remove-groups --build-id "BUILD_ID" --group "GROUP_ID" --confirm
  asc builds remove-groups --app "123456789" --latest --group "GROUP_ID" --confirm
  asc builds remove-groups --build-id "BUILD_ID" --group "External Testers" --confirm
  asc builds remove-groups --build-id "BUILD_ID" --group "GROUP1,GROUP2" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := selectors.validateForWrite(fs); err != nil {
				return err
			}

			if len(shared.SplitCSV(groups.String())) == 0 {
				return d.RequiredFlag("--group")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds remove-groups: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			buildID, err := selectors.resolveBuildID(requestCtx, client)
			if err != nil {
				return fmt.Errorf("builds remove-groups: %w", err)
			}

			resolvedGroups, _, err := resolveBuildBetaGroups(requestCtx, client, buildID, groups.String(), shared.ResolveBetaGroupsOptions{ExistingOnly: true})
			if err != nil {
				return fmt.Errorf("builds remove-groups: %w", err)
			}
			groupIDs := make([]string, 0, len(resolvedGroups))
			for _, group := range resolvedGroups {
				groupIDs = append(groupIDs, group.ID)
			}

			if err := client.RemoveBetaGroupsFromBuild(requestCtx, buildID, groupIDs); err != nil {
				return fmt.Errorf("builds remove-groups: failed to remove groups: %w", err)
			}

			fmt.Fprintf(d.IO.ErrOut, "Successfully removed %d group(s) from build %s\n", len(groupIDs), buildID)
			result := &asc.BuildBetaGroupsUpdateResult{
				BuildID:  buildID,
				GroupIDs: groupIDs,
				Action:   "removed",
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}
