package reviews

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newReviewSubmissionsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "review submissions",
		Name:        "submissions",
		ShortUsage:  "asc review submissions <subcommand> [flags]",
		ShortHelp:   "Manage App Store review submissions.",
		LongHelp: `Manage App Store review submissions.

The other submission commands are under "asc review":
  asc review submissions-get         Get a submission by ID
  asc review submissions-create      Create a submission
  asc review submissions-submit      Submit it for review
  asc review submissions-cancel      Cancel it
  asc review submissions-update      Update it
  asc review submissions-items-ids   List the IDs of its items

Examples:
  asc review submissions list --app "123456789"
  asc review submissions list --app "123456789" --platform IOS --state READY_FOR_REVIEW`,
	},
		newReviewSubmissionsNestedListCommand(d),
	)
}

// newReviewSubmissionsNestedListCommand exposes the existing list implementation
// under the discoverable `review submissions list` path.
func newReviewSubmissionsNestedListCommand(d *shared.Deps) *ffcli.Command {
	cmd := shared.RewriteCommandTreePath(
		newReviewSubmissionsListCommand(d),
		"asc review submissions-list",
		"asc review submissions list",
	)
	cmd.Name = "list"
	return cmd
}

func newReviewSubmissionsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submissions-list", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	global := fs.Bool("global", false, "Use top-level /v1/reviewSubmissions endpoint")
	platform := fs.String("platform", "", "Filter by platform: IOS, MAC_OS, TV_OS, VISION_OS (comma-separated)")
	state := fs.String("state", "", "Filter by state (comma-separated)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	itemFields := fs.String("item-fields", "", "Review submission item fields: "+strings.Join(reviewSubmissionItemFields, ", "))
	include := fs.String("include", "", "Include relationships: "+strings.Join(reviewSubmissionIncludes, ", "))
	includedFields := shared.BindIncludedFieldFlags(fs, reviewSubmissionIncludedResources)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submissions-list",
		ShortUsage: "asc review submissions-list [flags]",
		ShortHelp:  "List review submissions for an app or globally.",
		LongHelp: `List review submissions for an app or globally.

Examples:
  asc review submissions-list --app "123456789"
  asc review submissions-list --app "123456789" --platform IOS --state READY_FOR_REVIEW
  asc review submissions-list --app "123456789" --paginate
  asc review submissions-list --global --app "123456789"
  asc review submissions-list --global --app "123456789" --platform IOS --state READY_FOR_REVIEW`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 0 {
				return shared.WithDiagnostic(d.UsageError("unexpected positional arguments"), shared.DiagnosticInvalidInput, "")
			}
			if err := d.ValidatePaginationFlags(ctx, fs, "review submissions-list", 200, "global", "platform", "state", "limit", "item-fields", "include"); err != nil {
				return err
			}

			resolvedAppID := d.ResolveAppID(*appID)
			nextURL := strings.TrimSpace(*next)

			// Require one of --app or --global (unless --next is provided)
			if !*global && resolvedAppID == "" && nextURL == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app or --global is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("")
			}
			// Top-level /v1/reviewSubmissions requires filter[app].
			if *global && resolvedAppID == "" && nextURL == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required with --global (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			command := shared.RewriteUsageMessage(ctx, "review submissions-list")

			platforms, err := shared.NormalizeAppStoreVersionPlatforms(*platform)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
			}
			states, err := shared.NormalizeReviewSubmissionStates(*state)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--state")
			}
			normalizedItemFields, err := shared.NormalizeSelection(*itemFields, reviewSubmissionItemFields, "--item-fields")
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--item-fields")
			}
			normalizedIncludes, err := shared.NormalizeSelection(*include, reviewSubmissionIncludes, "--include")
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--include")
			}
			included, err := includedFields.ResolveWith(d, command, *next, normalizedIncludes)
			if err != nil {
				return err
			}
			if len(normalizedItemFields) != 0 && !slices.Contains(normalizedIncludes, "items") {
				normalizedIncludes = append(normalizedIncludes, "items")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review submissions-list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.ReviewSubmissionsOption{
				asc.Limit[asc.ReviewSubmissionsOption](*limit),
				asc.NextURL[asc.ReviewSubmissionsOption](*next),
				asc.WithReviewSubmissionsPlatforms(platforms),
				asc.WithReviewSubmissionsStates(states),
				asc.WithReviewSubmissionsItemFields(normalizedItemFields),
				asc.WithReviewSubmissionsInclude(normalizedIncludes),
				asc.WithIncludedFields[asc.ReviewSubmissionsOption](included),
			}
			if *global && resolvedAppID != "" {
				opts = append(opts, asc.WithReviewSubmissionsApps([]string{resolvedAppID}))
			}

			if *global {
				if *paginate {
					paginateOpts := append([]asc.ReviewSubmissionsOption{asc.Limit[asc.ReviewSubmissionsOption](200)}, opts...)
					resp, err := d.PaginateWithSpinner(
						requestCtx,
						func(ctx context.Context) (asc.PaginatedResponse, error) {
							return client.ListReviewSubmissions(ctx, paginateOpts...)
						},
						func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
							return client.ListReviewSubmissions(ctx, asc.NextURL[asc.ReviewSubmissionsOption](nextURL))
						},
					)
					if err != nil {
						return fmt.Errorf("review submissions-list: %w", err)
					}

					return d.PrintOutput(resp, *output.Output, *output.Pretty)
				}

				resp, err := client.ListReviewSubmissions(requestCtx, opts...)
				if err != nil {
					return fmt.Errorf("review submissions-list: failed to fetch: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			if *paginate {
				paginateOpts := append([]asc.ReviewSubmissionsOption{asc.Limit[asc.ReviewSubmissionsOption](200)}, opts...)
				resp, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						return client.GetReviewSubmissions(ctx, resolvedAppID, paginateOpts...)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetReviewSubmissions(ctx, resolvedAppID, asc.NextURL[asc.ReviewSubmissionsOption](nextURL))
					},
				)
				if err != nil {
					return fmt.Errorf("review submissions-list: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetReviewSubmissions(requestCtx, resolvedAppID, opts...)
			if err != nil {
				return fmt.Errorf("review submissions-list: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newReviewSubmissionsGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submissions-get", flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissions", "Review submission ID (required)")
	bindSubmissionIDAliases(fs)
	itemFields := fs.String("item-fields", "", "Review submission item fields: "+strings.Join(reviewSubmissionItemFields, ", "))
	include := fs.String("include", "", "Include relationships: "+strings.Join(reviewSubmissionIncludes, ", "))
	includedFields := shared.BindIncludedFieldFlags(fs, reviewSubmissionIncludedResources)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submissions-get",
		ShortUsage: "asc review submissions-get [flags]",
		ShortHelp:  "Get a review submission by ID.",
		LongHelp: `Get a review submission by ID.

Examples:
  asc review submissions-get --id "SUBMISSION_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 0 {
				return shared.WithDiagnostic(d.UsageError("unexpected positional arguments"), shared.DiagnosticInvalidInput, "")
			}
			normalizedItemFields, err := shared.NormalizeSelection(*itemFields, reviewSubmissionItemFields, "--item-fields")
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--item-fields")
			}
			normalizedIncludes, err := shared.NormalizeSelection(*include, reviewSubmissionIncludes, "--include")
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--include")
			}
			included, err := includedFields.ResolveWith(d, "review submissions-get", "", normalizedIncludes)
			if err != nil {
				return err
			}
			if len(normalizedItemFields) != 0 && !slices.Contains(normalizedIncludes, "items") {
				normalizedIncludes = append(normalizedIncludes, "items")
			}
			if strings.TrimSpace(*submissionID) == "" {
				return d.RequiredFlag("--id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review submissions-get: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetReviewSubmission(
				requestCtx,
				strings.TrimSpace(*submissionID),
				asc.WithReviewSubmissionItemFields(normalizedItemFields),
				asc.WithReviewSubmissionInclude(normalizedIncludes),
				asc.WithIncludedFields[asc.ReviewSubmissionOption](included),
			)
			if err != nil {
				err = shared.WithNotFoundRecovery(err, "--id", "--id takes a review submission ID. Find it with asc review submissions list --app APP_ID --paginate --output json and use the matching data[].id.")
				return fmt.Errorf("review submissions-get: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// reviewSubmissionIncludedResources maps each --include value that has no
// dedicated sparse-field flag to the resource it returns.
var reviewSubmissionIncludedResources = map[string]string{
	"app":                      "apps",
	"appStoreVersionForReview": "appStoreVersions",
	"submittedByActor":         "actors",
	"lastUpdatedByActor":       "actors",
}

var reviewSubmissionIncludes = []string{
	"app",
	"items",
	"appStoreVersionForReview",
	"submittedByActor",
	"lastUpdatedByActor",
}

func newReviewSubmissionsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submissions-create", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	platform := fs.String("platform", "IOS", "Platform: IOS, MAC_OS, TV_OS, VISION_OS")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submissions-create",
		ShortUsage: "asc review submissions-create [flags]",
		ShortHelp:  "Create a review submission.",
		LongHelp: `Create a review submission for an app.

Examples:
  asc review submissions-create --app "123456789" --platform IOS`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 0 {
				return shared.WithDiagnostic(d.UsageError("unexpected positional arguments"), shared.DiagnosticInvalidInput, "")
			}
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(*platform)
			if err != nil {
				return fmt.Errorf("review submissions-create: %w", shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform"))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review submissions-create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.CreateReviewSubmission(requestCtx, resolvedAppID, asc.Platform(normalizedPlatform))
			if err != nil {
				var partialErr *asc.ReviewSubmissionCreatePartialError
				if errors.As(err, &partialErr) && partialErr.Response != nil &&
					partialErr.Response.Data.Type == asc.ResourceTypeReviewSubmissions {
					submissionID := strings.TrimSpace(partialErr.Response.Data.ID)
					if submissionID != "" {
						// The submission is an empty unsubmitted draft
						// (READY_FOR_REVIEW), which App Store Connect refuses to
						// cancel, so name the commands that finish it instead.
						return fmt.Errorf(
							"review submissions-create: review submission %q may have been created; inspect it with `asc review submissions-get --id %s`. App Store Connect does not cancel an unsubmitted draft (READY_FOR_REVIEW): add items with `asc review items add --submission %s` and send it with `asc review submissions-submit --id %s --confirm`: %w",
							submissionID,
							submissionID,
							submissionID,
							submissionID,
							err,
						)
					}
				}
				return fmt.Errorf("review submissions-create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newReviewSubmissionsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submissions-update", flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissions", "Review submission ID (required)")
	bindSubmissionIDAliases(fs)
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS")
	submitted := fs.Bool("submitted", false, "Whether the submission is submitted (true/false)")
	canceled := fs.Bool("canceled", false, "Whether the submission is canceled (true/false)")
	clearPlatform := fs.Bool("clear-platform", false, "Set platform to JSON null")
	clearSubmitted := fs.Bool("clear-submitted", false, "Set submitted to JSON null")
	clearCanceled := fs.Bool("clear-canceled", false, "Set canceled to JSON null")
	confirm := fs.Bool("confirm", false, "Confirm submission or cancellation when setting it true")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submissions-update",
		ShortUsage: "asc review submissions-update --id \"SUBMISSION_ID\" [flags]",
		ShortHelp:  "Update a review submission.",
		LongHelp: `Update a review submission.

Use the matching --clear-* flag to send JSON null. Setting --submitted=true
or --canceled=true requires --confirm.

Examples:
  asc review submissions-update --id "SUBMISSION_ID" --platform IOS
  asc review submissions-update --id "SUBMISSION_ID" --submitted=false
  asc review submissions-update --id "SUBMISSION_ID" --clear-platform
  asc review submissions-update --id "SUBMISSION_ID" --canceled=true --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 0 {
				return shared.WithDiagnostic(d.UsageError("unexpected positional arguments"), shared.DiagnosticInvalidInput, "")
			}
			trimmedID := strings.TrimSpace(*submissionID)
			if trimmedID == "" {
				return d.RequiredFlag("--id")
			}

			platformProvided := shared.FlagProvided(fs, "platform")
			submittedProvided := shared.FlagProvided(fs, "submitted")
			canceledProvided := shared.FlagProvided(fs, "canceled")
			if platformProvided && *clearPlatform {
				return shared.WithDiagnostic(d.InvalidUsageError("--platform cannot be combined with --clear-platform"), shared.DiagnosticConflictingInput, "")
			}
			if submittedProvided && *clearSubmitted {
				return shared.WithDiagnostic(d.InvalidUsageError("--submitted cannot be combined with --clear-submitted"), shared.DiagnosticConflictingInput, "")
			}
			if canceledProvided && *clearCanceled {
				return shared.WithDiagnostic(d.InvalidUsageError("--canceled cannot be combined with --clear-canceled"), shared.DiagnosticConflictingInput, "")
			}
			if !platformProvided && !submittedProvided && !canceledProvided && !*clearPlatform && !*clearSubmitted && !*clearCanceled {
				return d.UpdateFlagRequired(fs, platform, submitted, canceled, clearPlatform, clearSubmitted, clearCanceled)
			}
			if canceledProvided && *canceled && !*confirm {
				return shared.WithDiagnostic(d.MissingUsageError("--confirm is required when --canceled=true"), shared.DiagnosticRequiredInputMissing, "--confirm")
			}
			if submittedProvided && *submitted && !*confirm {
				return shared.WithDiagnostic(d.MissingUsageError("--confirm is required when --submitted=true"), shared.DiagnosticRequiredInputMissing, "--confirm")
			}
			if submittedProvided && *submitted && canceledProvided && *canceled {
				return shared.WithDiagnostic(d.InvalidUsageError("--submitted=true cannot be combined with --canceled=true"), shared.DiagnosticConflictingInput, "")
			}

			attrs := asc.ReviewSubmissionUpdateAttributes{}
			if platformProvided {
				normalized, err := shared.NormalizeAppStoreVersionPlatform(*platform)
				if err != nil {
					return fmt.Errorf("review submissions-update: %w", shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform"))
				}
				value := asc.Platform(normalized)
				attrs.Platform = &asc.NullablePlatform{Value: &value}
			} else if *clearPlatform {
				attrs.Platform = &asc.NullablePlatform{}
			}
			if submittedProvided {
				attrs.Submitted = &asc.NullableBool{Value: submitted}
			} else if *clearSubmitted {
				attrs.Submitted = &asc.NullableBool{}
			}
			if canceledProvided {
				attrs.Canceled = &asc.NullableBool{Value: canceled}
			} else if *clearCanceled {
				attrs.Canceled = &asc.NullableBool{}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review submissions-update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.UpdateReviewSubmission(requestCtx, trimmedID, attrs)
			if err != nil {
				if canceledProvided && *canceled {
					err = d.ExplainReviewSubmissionNotCancellable(ctx, client, trimmedID, err)
				}
				return fmt.Errorf("review submissions-update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newReviewSubmissionsSubmitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submissions-submit", flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissions", "Review submission ID (required)")
	bindSubmissionIDAliases(fs)
	confirm := fs.Bool("confirm", false, "Confirm submission (required)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submissions-submit",
		ShortUsage: "asc review submissions-submit [flags]",
		ShortHelp:  "Submit a review submission.",
		LongHelp: `Submit a review submission for review.

When App Store Connect answers 409 and the submission is already
WAITING_FOR_REVIEW or IN_REVIEW, for example on a rerun, the command prints
the submission and exits 0 without changing it.

Examples:
  asc review submissions-submit --id "SUBMISSION_ID" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 0 {
				return shared.WithDiagnostic(d.UsageError("unexpected positional arguments"), shared.DiagnosticInvalidInput, "")
			}
			if strings.TrimSpace(*submissionID) == "" {
				return d.RequiredFlag("--id")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review submissions-submit: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			id := strings.TrimSpace(*submissionID)
			resp, err := client.SubmitReviewSubmission(requestCtx, id)
			if err != nil {
				// A rerun after the submit took effect gets a 409; the
				// read-back shows the submission already went to App Review.
				submission := readSubmissionAfterSubmitConflict(requestCtx, client, id, err)
				if submission == nil || !slices.Contains(submittedReviewSubmissionStates, submission.Data.Attributes.SubmissionState) {
					return withComplianceRequirementHint(withSubmissionNeedsVersionHint(requestCtx, client, submission, id, fmt.Errorf("review submissions-submit: %w", err)))
				}
				fmt.Fprintf(d.IO.ErrOut, "review submissions-submit: submission %s is already %s; nothing to submit\n", id, submission.Data.Attributes.SubmissionState)
				resp = submission
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newReviewSubmissionsCancelCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submissions-cancel", flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissions", "Review submission ID (required)")
	bindSubmissionIDAliases(fs)
	confirm := fs.Bool("confirm", false, "Confirm cancellation (required)")
	wait := fs.Bool("wait", false, "Wait until the canceled submission is COMPLETE")
	timeout := fs.Duration("timeout", replaceInReviewCancelTimeout, "Maximum time to wait with --wait")
	pollInterval := fs.Duration("poll-interval", replaceInReviewCancelPollInterval, "Polling interval for --wait")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submissions-cancel",
		ShortUsage: "asc review submissions-cancel [flags]",
		ShortHelp:  "Cancel a review submission.",
		LongHelp: `Cancel a review submission.

When App Store Connect refuses the cancel because the submission is already
CANCELING, the command prints the submission and exits 0.

The cancel takes a while: the submission is CANCELING first and ends as
COMPLETE. There is no CANCELED state. --wait reads the submission until it is
COMPLETE and prints that state; when --timeout passes first, the command fails
although the cancel itself was accepted.

Examples:
  asc review submissions-cancel --id "SUBMISSION_ID" --confirm
  asc review submissions-cancel --id "SUBMISSION_ID" --confirm --wait`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 0 {
				return shared.WithDiagnostic(d.UsageError("unexpected positional arguments"), shared.DiagnosticInvalidInput, "")
			}
			if strings.TrimSpace(*submissionID) == "" {
				return d.RequiredFlag("--id")
			}
			if !*wait && shared.FlagProvided(fs, "timeout", "poll-interval") {
				return d.InvalidUsageError("--timeout and --poll-interval require --wait")
			}
			if *timeout <= 0 {
				return d.InvalidUsageError("--timeout must be greater than 0")
			}
			if *pollInterval <= 0 {
				return d.InvalidUsageError("--poll-interval must be greater than 0")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review submissions-cancel: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			trimmedID := strings.TrimSpace(*submissionID)
			resp, err := client.CancelReviewSubmission(requestCtx, trimmedID)
			if err != nil {
				explained := d.ExplainReviewSubmissionNotCancellable(ctx, client, trimmedID, err)
				notCancellable, ok := errors.AsType[*shared.ReviewSubmissionNotCancellableError](explained)
				if !ok || notCancellable.State != asc.ReviewSubmissionStateCanceling || notCancellable.Submission == nil {
					return fmt.Errorf("review submissions-cancel: %w", explained)
				}
				fmt.Fprintf(d.IO.ErrOut, "review submissions-cancel: review submission %s is already CANCELING; nothing more to cancel\n", trimmedID)
				resp = notCancellable.Submission
			}

			if *wait && resp.Data.Attributes.SubmissionState != asc.ReviewSubmissionStateComplete {
				last, err := pollCanceledSubmission(ctx, d, client, trimmedID, *pollInterval, *timeout, func(state asc.ReviewSubmissionState) bool {
					return state == asc.ReviewSubmissionStateComplete
				})
				check := fmt.Sprintf("check it with `asc review submissions-get --id %s`", trimmedID)
				if errors.Is(err, errCancelUnfinished) {
					return shared.WithDiagnostic(fmt.Errorf(
						"review submissions-cancel: App Store Connect accepted the cancel, but review submission %s is still %s after %s; %s",
						trimmedID, canceledSubmissionState(last), *timeout, check,
					), shared.DiagnosticStateNotReady, "")
				}
				if err != nil {
					return fmt.Errorf("review submissions-cancel: App Store Connect accepted the cancel, but waiting for it stopped; %s: %w", check, err)
				}
				resp = last
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newReviewSubmissionsItemsIDsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("submissions-items-ids", flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissions", "Review submission ID (required)")
	bindSubmissionIDAliases(fs)
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submissions-items-ids",
		ShortUsage: "asc review submissions-items-ids --id \"SUBMISSION_ID\" [flags]",
		ShortHelp:  "List review submission item IDs for a submission.",
		LongHelp: `List review submission item IDs for a submission.

Examples:
  asc review submissions-items-ids --id "SUBMISSION_ID"
  asc review submissions-items-ids --id "SUBMISSION_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 0 {
				return shared.WithDiagnostic(d.UsageError("unexpected positional arguments"), shared.DiagnosticInvalidInput, "")
			}
			if err := d.ValidatePaginationFlags(ctx, fs, "review submissions-items-ids", 200, "limit"); err != nil {
				return err
			}
			trimmedID := strings.TrimSpace(*submissionID)
			if trimmedID == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review submissions-items-ids: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.LinkagesOption{
				asc.Limit[asc.LinkagesOption](*limit),
				asc.NextURL[asc.LinkagesOption](*next),
			}

			if *paginate {
				paginateOpts := append([]asc.LinkagesOption{asc.Limit[asc.LinkagesOption](200)}, opts...)
				resp, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						return client.GetReviewSubmissionItemsRelationships(ctx, trimmedID, paginateOpts...)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetReviewSubmissionItemsRelationships(ctx, trimmedID, asc.NextURL[asc.LinkagesOption](nextURL))
					},
				)
				if err != nil {
					return fmt.Errorf("review submissions-items-ids: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetReviewSubmissionItemsRelationships(requestCtx, trimmedID, opts...)
			if err != nil {
				return fmt.Errorf("review submissions-items-ids: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func bindSubmissionIDAliases(fs *flag.FlagSet) {
	for _, alias := range []string{"submission", "submission-id", "review-submission-id"} {
		shared.BindFlagAlias(fs, alias, "id")
	}
}
