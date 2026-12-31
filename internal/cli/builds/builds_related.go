package builds

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newBuildsAppCommand returns the builds app command group.
func newBuildsAppCommand(d *shared.Deps) *ffcli.Command {
	viewCmd := newBuildsAppViewCommand(d)

	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "app",
		ShortUsage: "asc builds app <subcommand> [flags]",
		ShortHelp:  "View the app related to a build.",
		LongHelp: `View the app related to a build.

Examples:
  asc builds app view --build-id "BUILD_ID"
  asc builds app view --app "123456789" --latest`,
	},
		viewCmd,
	)
}

// newBuildsAppViewCommand returns the builds app view subcommand.
func newBuildsAppViewCommand(d *shared.Deps) *ffcli.Command {
	return newBuildsRelatedViewCommand(d, "app", "View the app for a build.", func(ctx context.Context, client *asc.Client, buildID string) (any, error) {
		return client.GetBuildApp(ctx, buildID)
	})
}

func newBuildsRelatedViewCommand(d *shared.Deps, name, shortHelp string, fetch func(ctx context.Context, client *asc.Client, buildID string) (any, error)) *ffcli.Command {
	fs := d.NewFlagSet(name+" view", flag.ExitOnError)

	selectors := bindBuildSelectorFlags(d, fs, buildSelectorFlagOptions{reads: true})
	shared.BindFlagAlias(fs, "id", "build-id")
	output := d.BindOutputFlags(fs)

	cmdPath := "builds " + name + " view"
	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc " + cmdPath + " (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION])",
		ShortHelp:  shortHelp,
		LongHelp: fmt.Sprintf(`%[2]s

Examples:
  asc %[1]s --build-id "BUILD_ID"
  asc %[1]s --app "123456789" --latest`, cmdPath, shortHelp),
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := selectors.validate(); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", cmdPath, err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			buildID, err := selectors.resolveBuildID(requestCtx, client)
			if err != nil {
				return fmt.Errorf("%s: %w", cmdPath, err)
			}

			resp, err := fetch(requestCtx, client, buildID)
			if err != nil {
				return withBuildRelatedNotFoundRecovery(
					requestCtx,
					client,
					buildID,
					strings.TrimSpace(*selectors.buildID) != "",
					fmt.Errorf("%s: failed to fetch: %w", cmdPath, err),
				)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newBuildsPreReleaseVersionCommand returns the pre-release-version command group.
func newBuildsPreReleaseVersionCommand(d *shared.Deps) *ffcli.Command {
	viewCmd := newBuildsPreReleaseVersionViewCommand(d)

	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "pre-release-version",
		ShortUsage: "asc builds pre-release-version <subcommand> [flags]",
		ShortHelp:  "View the pre-release version related to a build.",
		LongHelp: `View the pre-release version related to a build.

Examples:
  asc builds pre-release-version view --build-id "BUILD_ID"
  asc builds pre-release-version view --app "123456789" --latest`,
	},
		viewCmd,
	)
}

// newBuildsPreReleaseVersionViewCommand returns the pre-release-version view subcommand.
func newBuildsPreReleaseVersionViewCommand(d *shared.Deps) *ffcli.Command {
	return newBuildsRelatedViewCommand(d, "pre-release-version", "View the pre-release version for a build.", func(ctx context.Context, client *asc.Client, buildID string) (any, error) {
		return client.GetBuildPreReleaseVersion(ctx, buildID)
	})
}

// newBuildsIconsCommand returns the builds icons command group.
func newBuildsIconsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "icons",
		ShortUsage: "asc builds icons <subcommand> [flags]",
		ShortHelp:  "List build icons for a build.",
		LongHelp: `List build icons for a build.

Examples:
  asc builds icons list --build-id "BUILD_ID"
  asc builds icons list --app "123456789" --latest`,
	},
		newBuildsIconsListCommand(d),
	)
}

// newBuildsIconsListCommand returns the builds icons list subcommand.
func newBuildsIconsListCommand(d *shared.Deps) *ffcli.Command {
	var selectors buildSelectorFlags

	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "icons list",
		Name:        "list",
		ShortUsage:  "asc builds icons list [flags]",
		ShortHelp:   "List build icons for a build.",
		LongHelp: `List build icons for a build.

Examples:
  asc builds icons list --build-id "BUILD_ID"
  asc builds icons list --app "123456789" --latest
  asc builds icons list --app "123456789" --latest --paginate`,
		TopLevel:             true,
		PaginateIgnoresLimit: true,
		Flags: func(fs *flag.FlagSet) func() error {
			selectors = bindBuildSelectorFlags(d, fs, buildSelectorFlagOptions{reads: true})
			shared.BindFlagAlias(fs, "id", "build-id")
			next := fs.Lookup("next").Value
			return func() error {
				if strings.TrimSpace(next.String()) == "" {
					return selectors.validate()
				}
				if err := selectors.validateNextPageSelectorFlags(); err != nil {
					return fmt.Errorf("builds icons list: %w", err)
				}
				return nil
			}
		},
		LookupParent: func(ctx context.Context, client *asc.Client, _ string) (string, error) {
			buildID, err := selectors.resolveBuildID(ctx, client)
			if err != nil {
				return "", fmt.Errorf("builds icons list: %w", err)
			}
			return buildID, nil
		},
		FetchPage: func(ctx context.Context, client *asc.Client, buildID string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetBuildIcons(ctx, buildID, asc.Limit[asc.BuildIconsOption](limit), asc.NextURL[asc.BuildIconsOption](next))
		},
	})
}

// newBuildsBetaAppReviewSubmissionCommand returns the beta-app-review-submission command group.
func newBuildsBetaAppReviewSubmissionCommand(d *shared.Deps) *ffcli.Command {
	viewCmd := newBuildsBetaAppReviewSubmissionViewCommand(d)

	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "beta-app-review-submission",
		ShortUsage: "asc builds beta-app-review-submission <subcommand> [flags]",
		ShortHelp:  "View beta app review submission for a build.",
		LongHelp: `View beta app review submission for a build.

Examples:
  asc builds beta-app-review-submission view --build-id "BUILD_ID"
  asc builds beta-app-review-submission view --app "123456789" --latest`,
	},
		viewCmd,
	)
}

// newBuildsBetaAppReviewSubmissionViewCommand returns the beta-app-review-submission view subcommand.
func newBuildsBetaAppReviewSubmissionViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("beta-app-review-submission view", flag.ExitOnError)

	selectors := bindBuildSelectorFlags(d, fs, buildSelectorFlagOptions{reads: true})
	shared.BindFlagAlias(fs, "id", "build-id")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc builds beta-app-review-submission view (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION])",
		ShortHelp:  "View beta app review submission for a build.",
		LongHelp: `View beta app review submission for a build.

Examples:
  asc builds beta-app-review-submission view --build-id "BUILD_ID"
  asc builds beta-app-review-submission view --app "123456789" --latest`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := selectors.validate(); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("builds beta-app-review-submission view: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			buildID, err := selectors.resolveBuildID(requestCtx, client)
			if err != nil {
				return fmt.Errorf("builds beta-app-review-submission view: %w", err)
			}

			resp, err := client.GetBuildBetaAppReviewSubmission(requestCtx, buildID)
			if err != nil {
				var missingErr asc.MissingBuildBetaAppReviewSubmissionError
				if errors.As(err, &missingErr) {
					// Apple answers 200 with {"data":null}: the build exists but was never
					// submitted. Print Apple's envelope unchanged and say what to run next.
					fmt.Fprintf(d.IO.ErrOut, "No beta app review submission exists for build %s. Submit it with: asc testflight review submit --build-id %q --confirm\n", buildID, buildID)
					return d.PrintOutputRows(missingErr.Body, *output.Output, *output.Pretty,
						[]string{"Build ID", "Beta App Review Submission"},
						[][]string{{buildID, "none submitted"}})
				}
				return withBuildRelatedNotFoundRecovery(
					requestCtx,
					client,
					buildID,
					strings.TrimSpace(*selectors.buildID) != "",
					fmt.Errorf("builds beta-app-review-submission view: failed to fetch: %w", err),
				)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func withBuildRelatedNotFoundRecovery(ctx context.Context, client *asc.Client, buildID string, directLookup bool, err error) error {
	if !directLookup || !asc.IsNotFound(err) {
		return err
	}
	if asc.IsMissingResourceOfType(err, "builds") {
		return withBuildIDNotFoundRecovery(err)
	}
	if asc.IsMissingResourceOfType(err, "buildBetaDetails") {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if _, buildErr := client.GetBuild(probeCtx, buildID); asc.IsNotFound(buildErr) {
			return withBuildIDNotFoundRecovery(err)
		}
	}
	return err
}

// newBuildsBuildBetaDetailCommand returns the build-beta-detail command group.
func newBuildsBuildBetaDetailCommand(d *shared.Deps) *ffcli.Command {
	viewCmd := newBuildsBuildBetaDetailViewCommand(d)

	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "build-beta-detail",
		ShortUsage: "asc builds build-beta-detail <subcommand> [flags]",
		ShortHelp:  "View build beta detail for a build.",
		LongHelp: `View build beta detail for a build.

Examples:
  asc builds build-beta-detail view --build-id "BUILD_ID"
  asc builds build-beta-detail view --app "123456789" --latest`,
	},
		viewCmd,
	)
}

// newBuildsBuildBetaDetailViewCommand returns the build-beta-detail view subcommand.
func newBuildsBuildBetaDetailViewCommand(d *shared.Deps) *ffcli.Command {
	return newBuildsRelatedViewCommand(d, "build-beta-detail", "View build beta detail for a build.", func(ctx context.Context, client *asc.Client, buildID string) (any, error) {
		detail, err := client.GetBuildBuildBetaDetail(ctx, buildID)
		if err == nil {
			shared.NoteApprovedBuildNotReleased(d.IO.ErrOut, buildID, detail.Data.Attributes)
		}
		return detail, err
	})
}
