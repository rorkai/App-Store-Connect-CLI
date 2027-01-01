package reviews

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newReviewItemsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("items", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "items",
		ShortUsage: "asc review items <subcommand> [flags]",
		ShortHelp:  "Manage review submission items.",
		LongHelp: `Manage review submission items.

Examples:
  asc review items list --submission "SUBMISSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type appStoreVersions --item-id "VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type inAppPurchaseVersions --item-id "IAP_VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type subscriptionVersions --item-id "SUBSCRIPTION_VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type subscriptionGroupVersions --item-id "GROUP_VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type retentionMessageVersions --item-id "RETENTION_MESSAGE_VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type appAssetLibraryImages --item-id "IMAGE_ID"
  asc review items update --id "ITEM_ID" --resolved true
  asc review items remove --id "ITEM_ID" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			reviewItemsListCommand(d, "list", "review items list", `asc review items list [flags]`, `asc review items list --submission "SUBMISSION_ID"
  asc review items list --submission "SUBMISSION_ID" --paginate`),
			reviewItemsAddCommand(d, "add", "review items add", `asc review items add [flags]`, `asc review items add --submission "SUBMISSION_ID" --item-type appStoreVersions --item-id "VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type inAppPurchaseVersions --item-id "IAP_VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type subscriptionVersions --item-id "SUBSCRIPTION_VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type subscriptionGroupVersions --item-id "GROUP_VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type retentionMessageVersions --item-id "RETENTION_MESSAGE_VERSION_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type appAssetLibraryImages --item-id "IMAGE_ID"
  asc review items add --submission "SUBMISSION_ID" --item-type gameCenterChallengeVersions --item-id "VERSION_ID"`),
			reviewItemsUpdateCommand(d, "update", "review items update", `asc review items update --id "ITEM_ID" [flags]`, `asc review items update --id "ITEM_ID" --resolved true
  asc review items update --id "ITEM_ID" --clear-removed`),
			reviewItemsRemoveCommand(d, "remove", "review items remove", `asc review items remove [flags]`, `asc review items remove --id "ITEM_ID" --confirm`),
		},
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				subcommand := strings.TrimSpace(args[0])
				if subcommand == "view" {
					return removedReviewItemDetailUsageError(d, "asc review items view")
				}
				return shared.WithDiagnostic(d.UsageErrorf("unexpected argument(s): %s", shared.SanitizeTerminal(subcommand)), shared.DiagnosticInvalidInput, "")
			}
			return flag.ErrHelp
		},
	}
}

func removedReviewItemDetailUsageError(d *shared.Deps, command string) error {
	return shared.WithJSONRecoveryHint(shared.WithDiagnostic(d.UsageErrorf(
		"`%s` was removed in 4.0.0; use `asc review items list --submission \"SUBMISSION_ID\"` instead",
		command,
	), shared.DiagnosticInvalidInput, ""), "Use `asc review items list --submission SUBMISSION_ID` instead.")
}

func newReviewItemsListCommand(d *shared.Deps) *ffcli.Command {
	return reviewItemsListCommand(d, "items-list", "review items-list", `asc review items-list [flags]`, `asc review items-list --submission "SUBMISSION_ID"
  asc review items-list --submission "SUBMISSION_ID" --include appStoreVersion
  asc review items-list --submission "SUBMISSION_ID" --paginate`)
}

const reviewProductIncludeHint = "For purchases and subscriptions, pass inAppPurchaseVersion, subscriptionVersion or subscriptionGroupVersion to --include."

func reviewItemsListCommand(d *shared.Deps, name, errorPrefix, shortUsage, examples string) *ffcli.Command {
	fs := d.NewFlagSet(name, flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "submission", "reviewSubmissions", "Review submission ID (required)")
	shared.BindFlagAlias(fs, "submission-id", "submission")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	fields := fs.String("fields", "", "Review item fields: "+strings.Join(reviewSubmissionItemFields, ", "))
	include := fs.String("include", "", "Include relationships: "+strings.Join(reviewSubmissionItemIncludes, ", "))
	includedFields := shared.BindIncludedFieldFlags(fs, reviewSubmissionItemIncludedResources)
	iapVersionFields := fs.String("iap-version-fields", "", "In-app purchase version fields: "+strings.Join(reviewSubmissionItemIAPVersionFields, ", "))
	subscriptionVersionFields := fs.String("subscription-version-fields", "", "Subscription version fields: "+strings.Join(reviewSubmissionItemSubscriptionVersionFields, ", "))
	subscriptionGroupVersionFields := fs.String("subscription-group-version-fields", "", "Subscription group version fields: "+strings.Join(reviewSubmissionItemSubscriptionGroupVersionFields, ", "))
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       name,
		ShortUsage: shortUsage,
		ShortHelp:  "List items in a review submission.",
		LongHelp: `List items in a review submission.

Table and markdown output show the type and ID of each item. JSON shows them
only for the relationships named in --include.

` + reviewProductIncludeHint + `

Examples:
  ` + examples,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, errorPrefix, 200, "limit", "fields", "include", "iap-version-fields", "subscription-version-fields", "subscription-group-version-fields"); err != nil {
				return err
			}
			if strings.TrimSpace(*submissionID) == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--submission")
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageErr(err)
			}
			// The Item Type and Item ID columns come from the relationships,
			// which App Store Connect only fills in when asked.
			includeValue := *include
			showTargets := format != "json" && strings.TrimSpace(*include+*fields+*next) == ""
			if showTargets {
				includeValue = strings.Join(reviewSubmissionItemIncludesFor(nil), ",")
			}
			opts, err := reviewItemsListOptions(d, *limit, *next, *fields, includeValue, *iapVersionFields, *subscriptionVersionFields, *subscriptionGroupVersionFields)
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}
			includeNames, err := shared.NormalizeSelection(*include, reviewSubmissionItemIncludes, "--include")
			if err != nil {
				return d.UsageErr(err)
			}
			included, err := includedFields.ResolveWith(d, errorPrefix, *next, includeNames)
			if err != nil {
				return err
			}
			opts = append(opts, asc.WithIncludedFields[asc.ReviewSubmissionItemsOption](included))
			submissionValue := strings.TrimSpace(*submissionID)
			if strings.TrimSpace(*next) != "" {
				submissionValue, err = asc.ReviewSubmissionItemsCursorSubmissionID(*next)
				if err != nil {
					return shared.WithDiagnostic(shared.NewValidationError(d.UsageErr(fmt.Errorf("%s: %w", errorPrefix, err))), shared.DiagnosticInvalidInput, "--next")
				}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.ReviewSubmissionItemsOption](200))
				resp, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						return client.GetReviewSubmissionItems(ctx, submissionValue, paginateOpts...)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetReviewSubmissionItems(ctx, submissionValue, asc.NextURL[asc.ReviewSubmissionItemsOption](nextURL))
					},
				)
				if err != nil {
					return fmt.Errorf("%s: %w", errorPrefix, err)
				}

				if items, ok := resp.(*asc.ReviewSubmissionItemsResponse); ok {
					if showTargets {
						if err := addReviewItemExperimentTargets(requestCtx, d, client, submissionValue, items); err != nil {
							return fmt.Errorf("%s: %w", errorPrefix, err)
						}
					}
					noteReviewItemsWithoutTarget(d, format, *fields, *next, includeNames, items)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetReviewSubmissionItems(requestCtx, submissionValue, opts...)
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}
			if showTargets {
				if err := addReviewItemExperimentTargets(requestCtx, d, client, submissionValue, resp); err != nil {
					return fmt.Errorf("%s: %w", errorPrefix, err)
				}
			}
			noteReviewItemsWithoutTarget(d, format, *fields, *next, includeNames, resp)

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// noteReviewItemsWithoutTarget names the --include values that were not asked
// for when JSON items do not show what they are.
func noteReviewItemsWithoutTarget(d *shared.Deps, format, fields, next string, asked []string, resp *asc.ReviewSubmissionItemsResponse) {
	if format != "json" || strings.TrimSpace(fields+next) != "" || resp == nil || !slices.ContainsFunc(resp.Data, reviewItemWithoutTarget) {
		return
	}
	suggested := reviewSubmissionItemIncludesFor(asked)
	if len(suggested) == len(asked) {
		suggested = []string{"appStoreVersionExperimentV2"}
		if slices.Contains(asked, "appStoreVersionExperimentV2") {
			suggested = []string{"appStoreVersionExperiment"}
		}
	}
	fmt.Fprintf(d.IO.ErrOut, "Note: some items do not show what they are; use --output table, or --include %s\n", strings.Join(suggested, ","))
}

func reviewItemWithoutTarget(item asc.ReviewSubmissionItemResource) bool {
	return !item.Relationships.HasTarget()
}

// reviewSubmissionItemIncludesFor returns every relationship that one request
// can include. App Store Connect refuses both experiment relationships
// together, so only the one already asked for stays, else the first.
func reviewSubmissionItemIncludesFor(asked []string) []string {
	excluded := "appStoreVersionExperimentV2"
	if slices.Contains(asked, excluded) {
		excluded = "appStoreVersionExperiment"
	}
	return slices.DeleteFunc(slices.Clone(reviewSubmissionItemIncludes), func(name string) bool { return name == excluded })
}

// addReviewItemExperimentTargets fills in items that the first read left
// without a target: V2 experiments need a read of their own. A
// failed read is only a warning, unless the command was interrupted.
func addReviewItemExperimentTargets(ctx context.Context, d *shared.Deps, client *asc.Client, submissionID string, resp *asc.ReviewSubmissionItemsResponse) error {
	if resp == nil || !slices.ContainsFunc(resp.Data, reviewItemWithoutTarget) {
		return nil
	}
	items, err := fetchAllSubmissionItems(ctx, client, submissionID, []string{"appStoreVersionExperimentV2"})
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return fmt.Errorf("failed to identify items: %w", ctx.Err())
		}
		fmt.Fprintf(d.IO.ErrOut, "Warning: could not read what some items are: %v\n", err)
		return nil
	}
	for i := range resp.Data {
		if !reviewItemWithoutTarget(resp.Data[i]) {
			continue
		}
		for _, item := range items {
			if item.ID == resp.Data[i].ID {
				resp.Data[i].Relationships = item.Relationships
			}
		}
	}
	return nil
}

var reviewSubmissionItemFields = []string{
	"state", "appStoreVersion", "appCustomProductPageVersion", "appAssetLibraryImage", "appAssetLibraryVideo", "appStoreVersionExperiment",
	"appStoreVersionExperimentV2", "appEvent", "backgroundAssetVersion", "gameCenterAchievementVersion",
	"gameCenterActivityVersion", "gameCenterChallengeVersion", "gameCenterLeaderboardSetVersion",
	"gameCenterLeaderboardVersion", "inAppPurchaseVersion", "subscriptionVersion", "subscriptionGroupVersion",
	"retentionMessageVersion",
}

var reviewSubmissionItemIncludes = reviewSubmissionItemFields[1:]

// reviewSubmissionItemIncludedResources maps each --include value that has no
// dedicated sparse-field flag to the resource it returns.
var reviewSubmissionItemIncludedResources = map[string]string{
	"appStoreVersion":                 "appStoreVersions",
	"appCustomProductPageVersion":     "appCustomProductPageVersions",
	"appAssetLibraryImage":            "appAssetLibraryImages",
	"appAssetLibraryVideo":            "appAssetLibraryVideos",
	"appStoreVersionExperiment":       "appStoreVersionExperiments",
	"appStoreVersionExperimentV2":     "appStoreVersionExperiments",
	"appEvent":                        "appEvents",
	"backgroundAssetVersion":          "backgroundAssetVersions",
	"gameCenterAchievementVersion":    "gameCenterAchievementVersions",
	"gameCenterActivityVersion":       "gameCenterActivityVersions",
	"gameCenterChallengeVersion":      "gameCenterChallengeVersions",
	"gameCenterLeaderboardSetVersion": "gameCenterLeaderboardSetVersions",
	"gameCenterLeaderboardVersion":    "gameCenterLeaderboardVersions",
	"retentionMessageVersion":         "retentionMessageVersions",
}

var (
	reviewSubmissionItemIAPVersionFields               = []string{"version", "state", "inAppPurchase", "image", "images", "localizations"}
	reviewSubmissionItemSubscriptionVersionFields      = []string{"version", "state", "subscription", "image", "images", "localizations"}
	reviewSubmissionItemSubscriptionGroupVersionFields = []string{"version", "state", "subscriptionGroup", "localizations"}
)

func reviewItemsListOptions(d *shared.Deps, limit int, next, fields, include, iapVersionFields, subscriptionVersionFields, subscriptionGroupVersionFields string) ([]asc.ReviewSubmissionItemsOption, error) {
	if strings.TrimSpace(next) != "" && (limit != 0 || strings.TrimSpace(fields) != "" || strings.TrimSpace(include) != "" ||
		strings.TrimSpace(iapVersionFields) != "" || strings.TrimSpace(subscriptionVersionFields) != "" || strings.TrimSpace(subscriptionGroupVersionFields) != "") {
		return nil, shared.WithDiagnostic(d.InvalidUsageError("--next cannot be combined with --limit, --fields, --include, or version sparse-field flags"), shared.DiagnosticConflictingInput, "")
	}

	itemFields, err := shared.NormalizeSelection(fields, reviewSubmissionItemFields, "--fields")
	if err != nil {
		return nil, shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--fields")
	}
	includes, err := shared.NormalizeSelection(include, reviewSubmissionItemIncludes, "--include")
	if err != nil {
		for _, name := range shared.SplitCSV(include) {
			switch name {
			case "inAppPurchase", "subscription", "subscriptionGroup":
				return nil, shared.WithDiagnostic(shared.WithJSONRecoveryHint(d.UsageErr(fmt.Errorf("--include must be one of: %s. %s", strings.Join(reviewSubmissionItemIncludes, ", "), reviewProductIncludeHint)), reviewProductIncludeHint), shared.DiagnosticInvalidInput, "--include")
			}
		}
		return nil, shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--include")
	}
	iapFields, err := shared.NormalizeSelection(iapVersionFields, reviewSubmissionItemIAPVersionFields, "--iap-version-fields")
	if err != nil {
		return nil, shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--iap-version-fields")
	}
	subscriptionFields, err := shared.NormalizeSelection(subscriptionVersionFields, reviewSubmissionItemSubscriptionVersionFields, "--subscription-version-fields")
	if err != nil {
		return nil, shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--subscription-version-fields")
	}
	groupFields, err := shared.NormalizeSelection(subscriptionGroupVersionFields, reviewSubmissionItemSubscriptionGroupVersionFields, "--subscription-group-version-fields")
	if err != nil {
		return nil, shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--subscription-group-version-fields")
	}
	addVersionRelationship := func(versionFields []string, relationship string) {
		if len(versionFields) == 0 {
			return
		}
		if !slices.Contains(includes, relationship) {
			includes = append(includes, relationship)
		}
		if len(itemFields) != 0 && !slices.Contains(itemFields, relationship) {
			itemFields = append(itemFields, relationship)
		}
	}
	addVersionRelationship(iapFields, "inAppPurchaseVersion")
	addVersionRelationship(subscriptionFields, "subscriptionVersion")
	addVersionRelationship(groupFields, "subscriptionGroupVersion")

	return []asc.ReviewSubmissionItemsOption{
		asc.Limit[asc.ReviewSubmissionItemsOption](limit),
		asc.NextURL[asc.ReviewSubmissionItemsOption](next),
		asc.WithReviewSubmissionItemsFields(itemFields),
		asc.WithReviewSubmissionItemsInclude(includes),
		asc.WithReviewSubmissionItemsInAppPurchaseVersionFields(iapFields),
		asc.WithReviewSubmissionItemsSubscriptionVersionFields(subscriptionFields),
		asc.WithReviewSubmissionItemsSubscriptionGroupVersionFields(groupFields),
	}, nil
}

func newReviewItemsAddCommand(d *shared.Deps) *ffcli.Command {
	return reviewItemsAddCommand(d, "items-add", "review items-add", `asc review items-add [flags]`, `asc review items-add --submission "SUBMISSION_ID" --item-type appStoreVersions --item-id "VERSION_ID"
  asc review items-add --submission "SUBMISSION_ID" --item-type inAppPurchaseVersions --item-id "IAP_VERSION_ID"
  asc review items-add --submission "SUBMISSION_ID" --item-type subscriptionVersions --item-id "SUBSCRIPTION_VERSION_ID"
  asc review items-add --submission "SUBMISSION_ID" --item-type subscriptionGroupVersions --item-id "GROUP_VERSION_ID"
  asc review items-add --submission "SUBMISSION_ID" --item-type appAssetLibraryVideos --item-id "VIDEO_ID"
  asc review items-add --submission "SUBMISSION_ID" --item-type gameCenterChallengeVersions --item-id "VERSION_ID"`)
}

func reviewItemsAddCommand(d *shared.Deps, name, errorPrefix, shortUsage, examples string) *ffcli.Command {
	fs := d.NewFlagSet(name, flag.ExitOnError)

	submissionID := shared.BindResourceIDFlag(fs, "submission", "reviewSubmissions", "Review submission ID (required)")
	itemTypeValues := strings.Join(reviewSubmissionItemTypeList(), ", ")
	itemType := fs.String("item-type", "", fmt.Sprintf("Item type: %s (required)", itemTypeValues))
	itemID := fs.String("item-id", "", "Item ID (required)")
	ifExists := shared.BindIfExistsFlag(fs, shared.IfExistsSkip)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       name,
		ShortUsage: shortUsage,
		ShortHelp:  "Add an item to a review submission.",
		LongHelp: `Add an item to a review submission.

Asset Library images and videos can be reviewed separately after the app has
an approved version. An asset placed on an App Store version (asc localizations
placements create) while that version is in, or goes into, a review submission
is reviewed with the version: adding it as its own item fails with "Asset is
locked by an embedded review submission". For the first app version, place the
assets on the version and submit the version. App Store Connect validates asset readiness when the
submission is submitted.

--if-exists controls what happens when App Store Connect answers 409 because
the item is already on the submission. fail (default) returns the error. skip
reads the existing item back, prints it, and exits 0. update is not supported:
a submission item carries no inputs to re-apply, so skip is the idempotent
form. Any other 409, including STATE_ERROR for a submission that is no longer
editable, keeps failing.

Examples:
  ` + examples,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*submissionID) == "" {
				return d.RequiredFlag("--submission")
			}
			if strings.TrimSpace(*itemType) == "" {
				return d.RequiredFlag("--item-type")
			}
			if strings.TrimSpace(*itemID) == "" {
				return d.RequiredFlag("--item-id")
			}

			normalizedType, err := normalizeReviewSubmissionItemType(*itemType)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--item-type")
			}

			ifExistsMode, err := d.ParseIfExistsMode(*ifExists, shared.IfExistsSkip)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			submissionValue := strings.TrimSpace(*submissionID)
			itemValue := strings.TrimSpace(*itemID)
			resp, err := client.CreateReviewSubmissionItem(requestCtx, submissionValue, normalizedType, itemValue)
			if err != nil {
				codes := reviewItemsAddExistsCodes
				if isReviewItemAlreadyAddedConflict(err, normalizedType, itemValue) {
					codes = []string{reviewItemAlreadyAddedCode}
				}
				existing, handled, resolveErr := shared.ResolveIfExistsConflict(ifExistsMode, err, codes, func() (*asc.ReviewSubmissionItemResponse, bool, error) {
					return findExistingReviewSubmissionItem(requestCtx, client, submissionValue, normalizedType, itemValue)
				})
				if resolveErr == nil && !handled {
					resolveErr = err
				}
				if resolveErr != nil {
					resolveErr = shared.WithIfExistsSkipHint(fmt.Errorf("%s: %w", errorPrefix, resolveErr), ifExistsMode, codes,
						fmt.Sprintf("%s %s is already on submission %s", normalizedType, itemValue, submissionValue), d.IfExistsSkipRerun("asc "+errorPrefix, fs))
					return withReviewItemsAddConflictHint(requestCtx, client, submissionValue, normalizedType, itemValue, resolveErr)
				}
				resp = existing
				fmt.Fprintf(d.IO.ErrOut, "%s: %s %s is already on submission %s as item %s; left unchanged (--if-exists %s)\n",
					errorPrefix, normalizedType, itemValue, submissionValue, existing.Data.ID, ifExistsMode)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newReviewItemsUpdateCommand(d *shared.Deps) *ffcli.Command {
	return reviewItemsUpdateCommand(d, "items-update", "review items-update", `asc review items-update --id "ITEM_ID" [flags]`, `asc review items-update --id "ITEM_ID" --resolved true
  asc review items-update --id "ITEM_ID" --clear-removed`)
}

func reviewItemsUpdateCommand(d *shared.Deps, name, errorPrefix, shortUsage, examples string) *ffcli.Command {
	fs := d.NewFlagSet(name, flag.ExitOnError)

	itemID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissionItems", "Review submission item ID (required)")
	resolved := fs.String("resolved", "", "Whether the item is resolved: true or false")
	removed := fs.String("removed", "", "Whether the item is removed: true or false")
	clearResolved := fs.Bool("clear-resolved", false, "Set resolved to JSON null")
	clearRemoved := fs.Bool("clear-removed", false, "Set removed to JSON null")
	confirm := fs.Bool("confirm", false, "Confirm removal when --removed=true")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       name,
		ShortUsage: shortUsage,
		ShortHelp:  "Update a review submission item's resolved or removed status.",
		LongHelp: `Update a review submission item.

Use --confirm when setting --removed=true.

Examples:
  ` + examples,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedID := strings.TrimSpace(*itemID)
			if trimmedID == "" {
				return d.RequiredFlag("--id")
			}
			resolvedProvided := shared.FlagProvided(fs, "resolved")
			removedProvided := shared.FlagProvided(fs, "removed")
			if resolvedProvided && *clearResolved {
				return fmt.Errorf("%s: %w", errorPrefix, shared.WithDiagnostic(d.InvalidUsageError("--resolved cannot be combined with --clear-resolved"), shared.DiagnosticConflictingInput, ""))
			}
			if removedProvided && *clearRemoved {
				return fmt.Errorf("%s: %w", errorPrefix, shared.WithDiagnostic(d.InvalidUsageError("--removed cannot be combined with --clear-removed"), shared.DiagnosticConflictingInput, ""))
			}
			if !resolvedProvided && !removedProvided && !*clearResolved && !*clearRemoved {
				return fmt.Errorf("%s: %w", errorPrefix, d.UpdateFlagRequired(fs, resolved, removed, clearResolved, clearRemoved))
			}

			attrs := asc.ReviewSubmissionItemUpdateAttributes{}
			if resolvedProvided {
				value, err := parseReviewSubmissionItemBool(d, *resolved, "--resolved")
				if err != nil {
					return fmt.Errorf("%s: %w", errorPrefix, err)
				}
				attrs.Resolved = &asc.NullableBool{Value: &value}
			} else if *clearResolved {
				attrs.Resolved = &asc.NullableBool{}
			}
			if removedProvided {
				value, err := parseReviewSubmissionItemBool(d, *removed, "--removed")
				if err != nil {
					return fmt.Errorf("%s: %w", errorPrefix, err)
				}
				if value && !*confirm {
					return fmt.Errorf("%s: %w", errorPrefix, shared.WithDiagnostic(d.MissingUsageError("--confirm is required when --removed=true"), shared.DiagnosticRequiredInputMissing, "--confirm"))
				}
				attrs.Removed = &asc.NullableBool{Value: &value}
			} else if *clearRemoved {
				attrs.Removed = &asc.NullableBool{}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.UpdateReviewSubmissionItem(requestCtx, trimmedID, attrs)
			if err != nil {
				return withComplianceRequirementHint(withReviewItemResolveHint(fmt.Errorf("%s: %w", errorPrefix, err)))
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func parseReviewSubmissionItemBool(d *shared.Deps, value, name string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, shared.WithDiagnostic(d.InvalidUsageErrorf("%s must be true or false", name), shared.DiagnosticInvalidInput, name)
	}
}

func newReviewItemsRemoveCommand(d *shared.Deps) *ffcli.Command {
	return reviewItemsRemoveCommand(d, "items-remove", "review items-remove", `asc review items-remove [flags]`, `asc review items-remove --id "ITEM_ID" --confirm`)
}

func reviewItemsRemoveCommand(d *shared.Deps, name, errorPrefix, shortUsage, examples string) *ffcli.Command {
	fs := d.NewFlagSet(name, flag.ExitOnError)

	itemID := shared.BindResourceIDFlag(fs, "id", "reviewSubmissionItems", "Review submission item ID (required)")
	confirm := fs.Bool("confirm", false, "Confirm removal (required)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       name,
		ShortUsage: shortUsage,
		ShortHelp:  "Remove an item from a review submission.",
		LongHelp: `Remove an item from a review submission.

Examples:
  ` + examples,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*itemID) == "" {
				return d.RequiredFlag("--id")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if err := client.DeleteReviewSubmissionItem(requestCtx, strings.TrimSpace(*itemID)); err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}

			result := &asc.DeleteResult{
				ID:      strings.TrimSpace(*itemID),
				Deleted: true,
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func normalizeReviewSubmissionItemType(value string) (asc.ReviewSubmissionItemType, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", &shared.MissingFlagError{Flag: "--item-type"}
	}
	if guidance, ok := removedReviewSubmissionItemTypeGuidance(trimmed); ok {
		return "", errors.New(guidance)
	}
	if itemType, ok := asc.ParseReviewSubmissionItemType(value); ok {
		return itemType, nil
	}
	return "", fmt.Errorf("--item-type must be one of: %s", strings.Join(reviewSubmissionItemTypeList(), ", "))
}

// Item types App Store Connect stopped accepting as review submission items.
// They are rejected with targeted migration guidance instead of the generic
// supported-value list.
const (
	removedItemTypeCustomProductPages   = "appCustomProductPages"
	removedItemTypeExperimentTreatments = "appStoreVersionExperimentTreatments"
	removedItemTypeExperimentV2Alias    = "appStoreVersionExperimentV2"
)

func removedReviewSubmissionItemTypeGuidance(value string) (string, bool) {
	switch value {
	case removedItemTypeExperimentV2Alias:
		return fmt.Sprintf(
			"--item-type %s was removed in 4.0.0; use --item-type %s",
			removedItemTypeExperimentV2Alias, asc.ReviewSubmissionItemTypeAppStoreVersionExperimentV2,
		), true
	case removedItemTypeExperimentTreatments:
		return fmt.Sprintf(
			"--item-type %s is deprecated and no longer supported by App Store Connect; experiment treatments cannot be added as review submission items",
			removedItemTypeExperimentTreatments,
		), true
	case removedItemTypeCustomProductPages:
		return fmt.Sprintf(
			"--item-type %s is deprecated and no longer supported by App Store Connect; pass an app custom product page version ID with --item-type %s",
			removedItemTypeCustomProductPages, asc.ReviewSubmissionItemTypeAppCustomProductPageVersion,
		), true
	}
	return "", false
}

func reviewSubmissionItemTypeList() []string {
	return asc.ReviewSubmissionItemTypeNames()
}

// reviewItemsAddExistsCodes lists the Apple 409 codes accepted as "this item is
// already on the submission" on POST /v1/reviewSubmissionItems. The duplicate
// is rejected on the linked resource's relationship. STATE_ERROR.* (the
// submission is no longer editable, or already submitted) is not on the list
// and keeps failing; the read-back is what finally proves the item is there.
var reviewItemsAddExistsCodes = []string{
	"ENTITY_ERROR.RELATIONSHIP.INVALID",
	"ENTITY_ERROR.ATTRIBUTE.INVALID.ALREADY_EXISTS",
	"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE",
}

const reviewItemAlreadyAddedCode = "ENTITY_ERROR.RELATIONSHIP.INVALID.NOT_ALLOWED"

func isReviewItemAlreadyAddedConflict(err error, itemType asc.ReviewSubmissionItemType, itemID string) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.Code != reviewItemAlreadyAddedCode {
		return false
	}
	// Apple uses this code for other relationship failures too. Require its
	// specific duplicate message before attempting the existing-item read-back.
	message := fmt.Sprintf("%s with id %s was already added to this reviewSubmission.", reviewSubmissionItemRelationshipName(itemType), itemID)
	return strings.TrimSpace(apiErr.Title) == message || strings.TrimSpace(apiErr.Detail) == message
}

// reviewSubmissionItemRelationshipName maps an item type to the relationship
// name the items endpoint uses for it. include= (not fields=) is what makes
// App Store Connect materialise the linkage, so the caller needs this name.
func reviewSubmissionItemRelationshipName(itemType asc.ReviewSubmissionItemType) string {
	switch itemType {
	case asc.ReviewSubmissionItemTypeAppStoreVersion:
		return "appStoreVersion"
	case asc.ReviewSubmissionItemTypeAppCustomProductPageVersion:
		return "appCustomProductPageVersion"
	case asc.ReviewSubmissionItemTypeAppAssetLibraryImage:
		return "appAssetLibraryImage"
	case asc.ReviewSubmissionItemTypeAppAssetLibraryVideo:
		return "appAssetLibraryVideo"
	case asc.ReviewSubmissionItemTypeAppEvent:
		return "appEvent"
	case asc.ReviewSubmissionItemTypeAppStoreVersionExperiment:
		return "appStoreVersionExperiment"
	case asc.ReviewSubmissionItemTypeAppStoreVersionExperimentV2:
		return "appStoreVersionExperimentV2"
	case asc.ReviewSubmissionItemTypeBackgroundAssetVersion:
		return "backgroundAssetVersion"
	case asc.ReviewSubmissionItemTypeGameCenterAchievementVersion:
		return "gameCenterAchievementVersion"
	case asc.ReviewSubmissionItemTypeGameCenterActivityVersion:
		return "gameCenterActivityVersion"
	case asc.ReviewSubmissionItemTypeGameCenterChallengeVersion:
		return "gameCenterChallengeVersion"
	case asc.ReviewSubmissionItemTypeGameCenterLeaderboardSetVersion:
		return "gameCenterLeaderboardSetVersion"
	case asc.ReviewSubmissionItemTypeGameCenterLeaderboardVersion:
		return "gameCenterLeaderboardVersion"
	case asc.ReviewSubmissionItemTypeInAppPurchaseVersion:
		return "inAppPurchaseVersion"
	case asc.ReviewSubmissionItemTypeSubscriptionVersion:
		return "subscriptionVersion"
	case asc.ReviewSubmissionItemTypeSubscriptionGroupVersion:
		return "subscriptionGroupVersion"
	case asc.ReviewSubmissionItemTypeRetentionMessageVersion:
		return "retentionMessageVersion"
	default:
		return ""
	}
}

// reviewSubmissionItemLinkedID returns the linked resource ID an item carries
// for the given item type. A relationship pointer can be non-nil with an empty
// Data.ID when Apple includes the key as "data":null for a type the item does
// not actually carry, so callers must compare real IDs.
func reviewSubmissionItemLinkedID(item asc.ReviewSubmissionItemResource, itemType asc.ReviewSubmissionItemType) string {
	if item.Relationships == nil {
		return ""
	}
	relationship := func(rel *asc.Relationship) string {
		if rel == nil {
			return ""
		}
		return strings.TrimSpace(rel.Data.ID)
	}
	switch itemType {
	case asc.ReviewSubmissionItemTypeAppStoreVersion:
		return relationship(item.Relationships.AppStoreVersion)
	case asc.ReviewSubmissionItemTypeAppCustomProductPageVersion:
		return relationship(item.Relationships.AppCustomProductPageVersion)
	case asc.ReviewSubmissionItemTypeAppAssetLibraryImage:
		return relationship(item.Relationships.AppAssetLibraryImage)
	case asc.ReviewSubmissionItemTypeAppAssetLibraryVideo:
		return relationship(item.Relationships.AppAssetLibraryVideo)
	case asc.ReviewSubmissionItemTypeAppEvent:
		return relationship(item.Relationships.AppEvent)
	case asc.ReviewSubmissionItemTypeAppStoreVersionExperiment:
		return relationship(item.Relationships.AppStoreVersionExperiment)
	case asc.ReviewSubmissionItemTypeAppStoreVersionExperimentV2:
		return relationship(item.Relationships.AppStoreVersionExperimentV2)
	case asc.ReviewSubmissionItemTypeBackgroundAssetVersion:
		return relationship(item.Relationships.BackgroundAssetVersion)
	case asc.ReviewSubmissionItemTypeGameCenterAchievementVersion:
		return relationship(item.Relationships.GameCenterAchievementVersion)
	case asc.ReviewSubmissionItemTypeGameCenterActivityVersion:
		return relationship(item.Relationships.GameCenterActivityVersion)
	case asc.ReviewSubmissionItemTypeGameCenterChallengeVersion:
		return relationship(item.Relationships.GameCenterChallengeVersion)
	case asc.ReviewSubmissionItemTypeGameCenterLeaderboardSetVersion:
		return relationship(item.Relationships.GameCenterLeaderboardSetVersion)
	case asc.ReviewSubmissionItemTypeGameCenterLeaderboardVersion:
		return relationship(item.Relationships.GameCenterLeaderboardVersion)
	case asc.ReviewSubmissionItemTypeInAppPurchaseVersion:
		return relationship(item.Relationships.InAppPurchaseVersion)
	case asc.ReviewSubmissionItemTypeSubscriptionVersion:
		return relationship(item.Relationships.SubscriptionVersion)
	case asc.ReviewSubmissionItemTypeSubscriptionGroupVersion:
		return relationship(item.Relationships.SubscriptionGroupVersion)
	case asc.ReviewSubmissionItemTypeRetentionMessageVersion:
		return relationship(item.Relationships.RetentionMessageVersion)
	default:
		return ""
	}
}

// findExistingReviewSubmissionItem reads back the item a 409 conflict referred
// to, keyed by the submission and the linked resource ID. It reports
// found=false when the submission carries no such item so the caller can
// surface the original conflict.
func findExistingReviewSubmissionItem(
	ctx context.Context,
	client *asc.Client,
	submissionID string,
	itemType asc.ReviewSubmissionItemType,
	itemID string,
) (*asc.ReviewSubmissionItemResponse, bool, error) {
	relationshipName := reviewSubmissionItemRelationshipName(itemType)
	if relationshipName == "" {
		return nil, false, fmt.Errorf("no relationship name for item type %q", itemType)
	}
	opts := []asc.ReviewSubmissionItemsOption{
		asc.WithReviewSubmissionItemsInclude([]string{relationshipName}),
		asc.Limit[asc.ReviewSubmissionItemsOption](200),
	}
	// The read-back is mutation evidence (a match turns the 409 into success),
	// so every page goes through the strict JSON:API envelope validation the
	// submit and background-asset preflights use.
	firstPage, err := client.GetReviewSubmissionItemsStrict(ctx, submissionID, opts...)
	if err != nil {
		return nil, false, err
	}
	var found *asc.ReviewSubmissionItemResponse
	itemFound := errors.New("review submission item found")
	err = asc.PaginateEach(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetReviewSubmissionItemsStrict(ctx, submissionID, asc.NextURL[asc.ReviewSubmissionItemsOption](nextURL))
	}, func(page asc.PaginatedResponse) error {
		items := page.(*asc.ReviewSubmissionItemsResponse)
		for _, candidate := range items.Data {
			// A REMOVED item is historical and no longer attached.
			if strings.EqualFold(strings.TrimSpace(candidate.Attributes.State), "REMOVED") {
				continue
			}
			if reviewSubmissionItemLinkedID(candidate, itemType) == itemID {
				// The collection item is the only available representation.
				found = &asc.ReviewSubmissionItemResponse{Data: candidate}
				return itemFound
			}
		}
		return nil
	})
	if errors.Is(err, itemFound) {
		return found, true, nil
	}
	return nil, false, err
}

// reviewItemResolveRejectedText is Apple's 409 detail when --resolved targets
// an item App Review did not reject.
const reviewItemResolveRejectedText = "can only be resolved when it is in REJECTED state"

// withReviewItemResolveHint says which items take --resolved and what to do
// for a submission that has none: App Store Connect lets only REJECTED items be
// marked resolved, and a submission without one is resubmitted as it is, after
// editing the version if needed. It does not suggest canceling: App Store
// Connect refuses to cancel an UNRESOLVED_ISSUES submission.
func withReviewItemResolveHint(err error) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict || !slices.ContainsFunc(append([]string{apiErr.Detail}, apiErr.AllDetails...), func(detail string) bool {
		return strings.Contains(detail, reviewItemResolveRejectedText)
	}) {
		return err
	}
	const hint = "Only items App Review rejected (state REJECTED) take --resolved. See each item's state with `asc review items list --submission SUBMISSION_ID`. When none is REJECTED there is nothing to resolve: edit the version if the fix needs it, then resubmit with `asc review submissions-submit --id SUBMISSION_ID --confirm`."
	return shared.WithRecoveryHints(err, hint, hint)
}
