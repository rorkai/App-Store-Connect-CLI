package localizations

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// LocalizationsCommand returns the localizations command with subcommands.
func NewLocalizationsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "localizations",
		ShortUsage: "asc localizations <subcommand> [flags]",
		ShortHelp:  "Manage App Store localization metadata.",
		LongHelp: `Manage App Store localization metadata.

Examples:
  asc localizations list --version "VERSION_ID"
  asc localizations view --id "LOCALIZATION_ID"
  asc localizations create --version "VERSION_ID" --locale "ja"
  asc localizations delete --app "APP_ID" --version "1.2.3" --locale "ja" --dry-run
  asc localizations supported-locales --version "VERSION_ID"
  asc localizations search-keywords list --localization-id "LOCALIZATION_ID"
  asc localizations preview-sets list --localization-id "LOCALIZATION_ID"
  asc localizations preview-sets view --id "PREVIEW_SET_ID"
  asc localizations screenshot-sets view --id "SCREENSHOT_SET_ID"
  asc localizations download --version "VERSION_ID" --path "./localizations"
  asc localizations upload --version "VERSION_ID" --path "./localizations"`,
	},
		newLocalizationsListCommand(d),
		newLocalizationsViewCommand(d),
		newLocalizationsCreateCommand(d),
		newLocalizationsUpdateCommand(d),
		newLocalizationsDeleteCommand(d),
		newLocalizationsSupportedLocalesCommand(d),
		newLocalizationsSearchKeywordsCommand(d),
		newLocalizationsPlacementsCommand(d),
		newLocalizationsPreviewSetsCommand(d),
		newLocalizationsScreenshotSetsCommand(d),
		newLocalizationsDownloadCommand(d),
		newLocalizationsUploadCommand(d),
	)
}

// nextConflicts adds --locale to the flags --next refuses. A blank --locale
// filters nothing, so it counts as left out.
func nextConflicts(locale string, flags ...string) []string {
	if strings.TrimSpace(locale) != "" {
		flags = append(flags, "locale")
	}
	return flags
}

// LocalizationsListCommand returns the list localizations subcommand.
func newLocalizationsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version", "appStoreVersions", "App Store version ID, or a version string such as 1.2.3 with --app; defaults to the --app's active editable version, then a developer-removed version, else its live version")
	shared.BindFlagAlias(fs, "version-id", "version")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	shared.BindFlagAlias(fs, "app-id", "app")
	appInfoID := shared.BindResourceIDFlag(fs, "app-info", "appInfos", "App Info ID (implies --type app-info)")
	shared.BindFlagAlias(fs, "app-info-id", "app-info")
	var platform localizationPlatformFlag
	fs.Var(&platform, "platform", "Platform used to pick the version when --version is omitted or is a version string with --app: IOS, MAC_OS, TV_OS, or VISION_OS")
	locType := fs.String("type", shared.LocalizationTypeVersion, "Localization type: version (default) or app-info")
	appInfoFields := fs.String("app-info-fields", "", "Sparse app info fields for app-info localizations: "+strings.Join(shared.AppInfoSparseFields, ", ")+" (kidsAgeBand is deprecated; removed from API 4.5; prefer age-rating data)")
	include := shared.BindLocalizationIncludeFlags(fs, "Include related resources for version localizations", versionLocalizationIncludeList())
	includedFields := shared.BindIncludedFieldFlags(fs, map[string]string{"appStoreVersion": "appStoreVersions", "appScreenshotSets": "appScreenshotSets", "appPreviewSets": "appPreviewSets"})
	locale := fs.String("locale", "", "Filter by locale(s), comma-separated")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc localizations list [flags]",
		ShortHelp:  "List localization metadata for an app or version.",
		LongHelp: `List localization metadata for an app or version.

For version localizations, omit --version to use the --app's newest active editable
App Store version (PREPARE_FOR_SUBMISSION, DEVELOPER_REJECTED, REJECTED,
METADATA_REJECTED, READY_FOR_REVIEW, WAITING_FOR_REVIEW, or INVALID_BINARY),
then a DEVELOPER_REMOVED_FROM_SALE version, and finally the live version. The selected version is reported on stderr.
Pass --platform when the app has candidate versions on more than one platform.

--version accepts an App Store version ID. With --app (or ASC_APP_ID), it
also accepts a version string such as 1.2.3, resolved on the app (pass
--platform when the same version string exists on more than one platform).
A value that is not a numeric version string is always treated as a version
ID.

Table and markdown output include each localization's ID, which is the value
--version-localization and --localization-id flags expect.

Examples:
  asc localizations list --app "APP_ID" --version "1.2.3" --output table
  asc localizations list --version "VERSION_ID"
  asc localizations list --app "APP_ID"
  asc localizations list --app "APP_ID" --platform IOS
  asc localizations list --app "APP_ID" --type app-info --app-info-fields state,primaryCategory
  asc localizations list --version "VERSION_ID" --locale "en-US,ja"
  asc localizations list --version "VERSION_ID" --include "appScreenshotSets,appPreviewSets"
  asc localizations list --version "VERSION_ID" --include placements --placements-limit 50
  asc localizations list --version "VERSION_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "localizations list", 200, nextConflicts(*locale, "placements-limit")...); err != nil {
				return err
			}

			normalizedType, err := shared.NormalizeLocalizationType(*locType)
			if err != nil {
				return shared.WithDiagnostic(
					d.WithUsageHint(d.UsageErr(fmt.Errorf("localizations list: %w", err)), "Pass --type version or --type app-info."),
					shared.DiagnosticInvalidInput,
					"--type",
				)
			}
			if normalizedType == shared.LocalizationTypeAppInfo && shared.FlagProvided(fs, "version") {
				return versionRequiresVersionTypeError(d, fs)
			}
			if normalizedType, err = typeImpliedByAppInfo(d, fs, normalizedType, "list"); err != nil {
				return err
			}
			appInfoFieldsProvided := false
			includeProvided := false
			fs.Visit(func(f *flag.Flag) {
				appInfoFieldsProvided = appInfoFieldsProvided || f.Name == "app-info-fields"
				includeProvided = includeProvided || f.Name == "include"
			})
			versionValue := strings.TrimSpace(*versionID)
			appSelector := d.ResolveAppSelector(*appID)
			// With --app, a numeric dotted value such as 1.2.3 is a version
			// string to resolve on the app. Version resource IDs are UUIDs,
			// so every other value keeps its version-ID meaning.
			versionIsString := normalizedType == shared.LocalizationTypeVersion &&
				versionValue != "" &&
				appSelector.Value != "" &&
				shared.IsAppStoreVersionString(versionValue)
			if strings.TrimSpace(*next) == "" && appSelector.Value == "" && normalizedType == shared.LocalizationTypeVersion && versionValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --version is required for version localizations (or pass --app to use the app's editable or live version)")
				return shared.WithJSONRecoveryHint(shared.MissingRequiredUsageError("--version"), "Pass --version VERSION_ID or --app APP_ID to list version localizations.")
			}
			if normalizedType == shared.LocalizationTypeAppInfo && appSelector.Value == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required for app-info localizations")
				return shared.WithJSONRecoveryHint(shared.MissingRequiredUsageError("--app"), "Pass --app APP_ID (or set ASC_APP_ID) with --type app-info.")
			}
			normalizedPlatform := ""
			if err := platform.checkConflict(d); err != nil {
				return err
			}
			if platform.provided {
				if normalizedType != shared.LocalizationTypeVersion {
					return shared.WithDiagnostic(
						shared.WithJSONRecoveryHint(d.UsageError("--platform requires --type version"), appInfoPlatformHint),
						shared.DiagnosticPlatformWithAppInfo,
						"--platform",
					)
				}
				if versionValue != "" && !versionIsString {
					return shared.WithDiagnostic(
						shared.WithJSONRecoveryHint(d.UsageError("--platform only applies when --version is omitted or is a version string with --app"), "Omit --platform when passing a version ID, or pass --app APP_ID with an optional version string and --platform."),
						shared.DiagnosticPlatformWithVersionID,
						"--platform",
					)
				}
				// A links.next cursor already points at one version's page, so
				// there is no default version left to select.
				if strings.TrimSpace(*next) != "" {
					return shared.WithDiagnostic(
						shared.WithJSONRecoveryHint(d.InvalidUsageError("--platform cannot be combined with --next"), "Omit --platform when paginating with --next."),
						shared.DiagnosticConflictingInput,
						"--platform",
					)
				}
				value, err := shared.NormalizeAppStoreVersionPlatform(platform.value)
				if err != nil {
					return shared.WithDiagnostic(
						d.UsageErr(err),
						shared.DiagnosticInvalidInput,
						"--platform",
					)
				}
				normalizedPlatform = value
			}
			if strings.TrimSpace(*next) != "" && appInfoFieldsProvided {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(d.InvalidUsageError("--next cannot be combined with --app-info-fields"), "Omit --app-info-fields when paginating with --next."),
					shared.DiagnosticConflictingInput,
					"--app-info-fields",
				)
			}
			// A links.next cursor already carries the query it was created with,
			// so honoring --include here would silently drop the requested
			// relationships instead of changing the request.
			if strings.TrimSpace(*next) != "" && includeProvided {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(d.InvalidUsageError("--next cannot be combined with --include"), "Omit --include when paginating with --next."),
					shared.DiagnosticConflictingInput,
					"--include",
				)
			}
			if includeProvided && normalizedType != shared.LocalizationTypeVersion {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(d.UsageError("--include requires --type version"), "Pass --type version with --include, or omit --include for --type app-info."),
					shared.DiagnosticConflictingInput,
					"--include",
				)
			}
			includeValues, placementsLimit, err := include.ResolveWith(d)
			if err != nil {
				return err
			}
			included, err := includedFields.ResolveWith(d, "localizations list", *next, includeValues)
			if err != nil {
				return err
			}
			appInfoFieldsHint := shared.JSONHint("Pass a comma-separated --app-info-fields list from: " + strings.Join(shared.AppInfoSparseFields, ", ") + ".")
			appInfoFieldValues, err := shared.NormalizeSelection(*appInfoFields, shared.AppInfoSparseFields, "--app-info-fields")
			if err != nil {
				return d.UsageErr(err)
			}
			if appInfoFieldsProvided && len(appInfoFieldValues) == 0 {
				return shared.WithDiagnostic(shared.WithJSONRecoveryHint(d.InvalidUsageError("--app-info-fields must not be empty"), appInfoFieldsHint), shared.DiagnosticInvalidInput, "--app-info-fields")
			}
			if appInfoFieldsProvided && normalizedType != shared.LocalizationTypeAppInfo {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(d.UsageError("--app-info-fields requires --type app-info"), "Pass --type app-info (with --app APP_ID) when using --app-info-fields, or omit --app-info-fields for version localizations."),
					shared.DiagnosticConflictingInput,
					"--app-info-fields",
				)
			}

			locales := shared.SplitCSV(*locale)

			switch normalizedType {
			case shared.LocalizationTypeVersion:
				resolvedVersionID := strings.TrimSpace(*versionID)
				resolvedAppID := appSelector.Value

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("localizations list: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				nextValue := strings.TrimSpace(*next)
				if resolvedAppID != "" || nextValue != "" {
					requestCtx = asc.WithNoRedirectReads(requestCtx)
				}
				namesVersion := nextValue != "" || (resolvedVersionID != "" && !versionIsString)
				if resolvedAppID != "" && !namesVersion {
					resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
					if err != nil {
						return fmt.Errorf("localizations list: resolve app: %w", err)
					}
				}
				if nextValue != "" {
					scopedNextURL, cursorVersionID, nextErr := appStoreVersionLocalizationsScopedURL(nextValue)
					if nextErr != nil {
						return d.UsageErr(fmt.Errorf("localizations list: %w", nextErr))
					}
					if !versionIsString && resolvedVersionID != "" && resolvedVersionID != cursorVersionID {
						return d.InvalidUsageErrorf("localizations list: --version %q does not match the --next target %q", resolvedVersionID, cursorVersionID)
					}
					nextValue, err = client.ValidateNoRedirectReadContinuation(requestCtx, scopedNextURL, fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", url.PathEscape(cursorVersionID)))
					if err != nil {
						return d.UsageErr(fmt.Errorf("localizations list: %w", err))
					}
					resolvedVersionID = cursorVersionID
				}
				if resolvedAppID != "" && namesVersion {
					_, ownedVersion, err := shared.ResolveAppStoreVersionForRead(requestCtx, client, appSelector, resolvedVersionID, "")
					if err != nil {
						err = fmt.Errorf("localizations list: verify version ownership: %w", err)
						if nextValue == "" {
							err = withVersionIDNotFoundRecovery(err, resolvedVersionID)
						}
						return err
					}
					if versionIsString {
						returnedVersion := strings.TrimSpace(ownedVersion.Attributes.VersionString)
						if returnedVersion != versionValue {
							return d.InvalidUsageErrorf("localizations list: --version %q does not match the cursor version %q", versionValue, returnedVersion)
						}
					}
					resolvedVersionID = ownedVersion.ID
				}
				if versionIsString && nextValue == "" {
					resolvedVersionID, err = resolveLocalizationsVersionString(requestCtx, d, client, resolvedAppID, versionValue, normalizedPlatform)
					if err != nil {
						if errors.Is(err, flag.ErrHelp) {
							return err
						}
						return fmt.Errorf("localizations list: %w", err)
					}
				} else if resolvedVersionID == "" && nextValue == "" {
					resolved, err := d.ResolveAndAnnounceDefaultAppStoreVersion(requestCtx, client, resolvedAppID, normalizedPlatform, "--version")
					if err != nil {
						if errors.Is(err, flag.ErrHelp) {
							return err
						}
						return fmt.Errorf("localizations list: %w", err)
					}
					resolvedVersionID = resolved.ID
				}

				opts := []asc.AppStoreVersionLocalizationsOption{
					asc.Limit[asc.AppStoreVersionLocalizationsOption](*limit),
					asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextValue),
				}
				if len(locales) > 0 {
					opts = append(opts, asc.WithAppStoreVersionLocalizationLocales(locales))
				}
				if len(includeValues) > 0 {
					opts = append(opts,
						asc.WithAppStoreVersionLocalizationsInclude(includeValues),
						asc.WithAppStoreVersionLocalizationsPlacementsLimit(placementsLimit),
						asc.WithIncludedFields[asc.AppStoreVersionLocalizationsOption](included),
					)
				}

				if *paginate {
					// Fetch first page with limit set for consistent pagination.
					// Later pages ride links.next, which preserves include, and
					// PaginateAll merges the included resources per page.
					paginateOpts := append(opts, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
					firstPage, err := client.GetAppStoreVersionLocalizations(requestCtx, resolvedVersionID, paginateOpts...)
					if err != nil {
						return withVersionIDNotFoundRecovery(fmt.Errorf("localizations list: failed to fetch: %w", err), *versionID)
					}

					// Fetch all remaining pages
					resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						expectedPath := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", url.PathEscape(resolvedVersionID))
						nextURL, err := client.ValidateNoRedirectReadContinuation(ctx, nextURL, expectedPath)
						if err != nil {
							return nil, err
						}
						return client.GetAppStoreVersionLocalizations(ctx, resolvedVersionID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURL))
					})
					if err != nil {
						return fmt.Errorf("localizations list: %w", err)
					}
					return d.PrintOutput(resp, *output.Output, *output.Pretty)
				}

				resp, err := client.GetAppStoreVersionLocalizations(requestCtx, resolvedVersionID, opts...)
				if err != nil {
					return withVersionIDNotFoundRecovery(fmt.Errorf("localizations list: failed to fetch: %w", err), *versionID)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			case shared.LocalizationTypeAppInfo:
				resolvedAppID := appSelector.Value
				nextValue := strings.TrimSpace(*next)
				if resolvedAppID == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --app is required for app-info localizations")
					return shared.MissingRequiredUsageError("--app")
				}
				d.WarnDeprecatedAppInfoFields(appInfoFieldValues, *next)

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("localizations list: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				appInfo := strings.TrimSpace(*appInfoID)
				resolvedAppID = ""
				if app := appSelector.ForRead(appInfo, nextValue); app.Value != "" {
					resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, app)
					if err != nil {
						return fmt.Errorf("localizations: resolve app: %w", err)
					}
				}
				requestCtx = asc.WithNoRedirectReads(requestCtx)

				nextURLValue := nextValue
				outputFormat := strings.ToLower(strings.TrimSpace(*output.Output))
				nonJSONOutput := outputFormat != "" && outputFormat != "json"
				if nonJSONOutput && nextValue == "" && !*paginate && *limit == 0 && appInfo == "" && len(appInfoFieldValues) == 0 && len(locales) == 0 {
					resolvedInfoID, includedResp, err := fetchAppInfoWithIncludedLocalizations(requestCtx, d, client, resolvedAppID)
					if err != nil {
						return withAppInfoIDNotFoundRecovery(fmt.Errorf("localizations list: %w", err), *appInfoID)
					}
					if includedResp != nil {
						return d.PrintOutput(includedResp, *output.Output, *output.Pretty)
					}
					appInfo = resolvedInfoID
				} else if nextValue != "" {
					scopedNextURL, nextInfoID, nextErr := appInfoLocalizationsScopedURL(nextValue)
					if nextErr != nil {
						return d.UsageErr(fmt.Errorf("localizations list: %w", nextErr))
					}
					nextURLValue = scopedNextURL
					if appInfo != "" && appInfo != nextInfoID {
						return d.InvalidUsageErrorf("localizations list: --app-info %q does not match the --next target %q", appInfo, nextInfoID)
					}
					appInfo, err = d.ResolveAppInfoIDWithFlag(requestCtx, client, resolvedAppID, nextInfoID, "--app-info")
					if err != nil {
						return fmt.Errorf("localizations list: %w", err)
					}
				} else {
					appInfo, err = d.ResolveAppInfoIDWithFlag(requestCtx, client, resolvedAppID, appInfo, "--app-info")
					if err != nil {
						return withAppInfoIDNotFoundRecovery(fmt.Errorf("localizations list: %w", err), *appInfoID)
					}
				}

				opts := []asc.AppInfoLocalizationsOption{
					asc.Limit[asc.AppInfoLocalizationsOption](*limit),
					asc.NextURL[asc.AppInfoLocalizationsOption](nextURLValue),
				}
				if len(appInfoFieldValues) > 0 {
					opts = append(
						opts,
						asc.WithAppInfoLocalizationsAppInfoFields(appInfoFieldValues),
						asc.WithAppInfoLocalizationsInclude([]string{"appInfo"}),
					)
				}
				if len(locales) > 0 {
					opts = append(opts, asc.WithAppInfoLocalizationLocales(locales))
				}

				if *paginate {
					// Fetch first page with limit set for consistent pagination
					paginateOpts := append(opts, asc.Limit[asc.AppInfoLocalizationsOption](200))
					firstPage, err := client.GetAppInfoLocalizations(requestCtx, appInfo, paginateOpts...)
					if err != nil {
						return withAppInfoIDNotFoundRecovery(fmt.Errorf("localizations list: failed to fetch: %w", err), *appInfoID)
					}

					// Fetch all remaining pages
					resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						scopedNextURL, nextInfoID, nextErr := appInfoLocalizationsScopedURL(nextURL)
						if nextErr != nil {
							return nil, nextErr
						}
						if nextInfoID != appInfo {
							return nil, fmt.Errorf("--next target %q does not match selected app info %q", nextInfoID, appInfo)
						}
						return client.GetAppInfoLocalizations(ctx, appInfo, asc.NextURL[asc.AppInfoLocalizationsOption](scopedNextURL))
					})
					if err != nil {
						return fmt.Errorf("localizations list: %w", err)
					}
					return d.PrintOutput(resp, *output.Output, *output.Pretty)
				}

				resp, err := client.GetAppInfoLocalizations(requestCtx, appInfo, opts...)
				if err != nil {
					return withAppInfoIDNotFoundRecovery(fmt.Errorf("localizations list: failed to fetch: %w", err), *appInfoID)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			default:
				return fmt.Errorf("localizations list: unsupported type %q", normalizedType)
			}
		},
	}
}

const appInfoLocalizationsIncludeLimit = 50

// fetchAppInfoWithIncludedLocalizations resolves the default app info for appID
// and requests its appInfoLocalizations inline so the common non-paginated list
// completes in one HTTP request. When the included list is absent or may be
// truncated at the include limit, it returns (appInfoID, nil, nil) so the caller
// falls back to GetAppInfoLocalizations.
func fetchAppInfoWithIncludedLocalizations(ctx context.Context, d *shared.Deps, client *asc.Client, appID string) (string, *asc.AppInfoLocalizationsResponse, error) {
	resp, err := client.GetAppInfos(
		ctx,
		appID,
		asc.WithAppInfoInclude([]string{"appInfoLocalizations"}),
		asc.WithAppInfoLocalizationsIncludeLimit(appInfoLocalizationsIncludeLimit),
	)
	if err != nil {
		return "", nil, err
	}
	if resp == nil {
		return "", nil, fmt.Errorf("empty app infos response for app %q", appID)
	}
	if strings.TrimSpace(resp.Links.Next) != "" {
		return "", nil, shared.MarkAmbiguousSelectionSample(shared.AmbiguousAppInfoError(appID, "--app-info", asc.AppInfoCandidates(resp.Data)))
	}
	if len(resp.Data) == 0 {
		return "", nil, fmt.Errorf("no app info found for app %q", appID)
	}

	candidates := asc.AppInfoCandidates(resp.Data)
	if current := asc.CurrentAppInfoCandidates(candidates); len(current) > 0 {
		candidates = current
	}
	selectedID := ""
	if len(candidates) == 1 {
		selectedID = candidates[0].ID
	} else if selected, ok := shared.AutoSelectAppInfo(candidates); ok {
		fmt.Fprintf(d.IO.ErrOut, "Multiple app infos found for app %s, auto-selected %s (%s).\n", appID, selected.ID, selected.State)
		selectedID = selected.ID
	} else {
		return "", nil, shared.AmbiguousAppInfoError(appID, "--app-info", candidates)
	}

	var selectedAppInfo *asc.Resource[asc.AppInfoAttributes]
	for index := range resp.Data {
		if resp.Data[index].ID == selectedID {
			selectedAppInfo = &resp.Data[index]
			break
		}
	}
	if selectedAppInfo == nil {
		return selectedID, nil, nil
	}
	includedResp := extractIncludedAppInfoLocalizations(*selectedAppInfo, resp.Included)
	return selectedID, includedResp, nil
}

func extractIncludedAppInfoLocalizations(appInfo asc.Resource[asc.AppInfoAttributes], rawIncluded json.RawMessage) *asc.AppInfoLocalizationsResponse {
	if len(appInfo.Relationships) == 0 {
		return nil
	}
	var relationships struct {
		AppInfoLocalizations *struct {
			Data  []asc.ResourceData `json:"data"`
			Links struct {
				Related string `json:"related,omitempty"`
			} `json:"links,omitempty"`
			Meta json.RawMessage `json:"meta,omitempty"`
		} `json:"appInfoLocalizations"`
	}
	if err := json.Unmarshal(appInfo.Relationships, &relationships); err != nil || relationships.AppInfoLocalizations == nil || relationships.AppInfoLocalizations.Data == nil {
		return nil
	}
	linkages := relationships.AppInfoLocalizations.Data
	if len(linkages) >= appInfoLocalizationsIncludeLimit {
		return nil
	}
	if total := asc.ParsePagingTotal(relationships.AppInfoLocalizations.Meta); total > len(linkages) {
		return nil
	}
	links := asc.Links{Self: strings.TrimSpace(relationships.AppInfoLocalizations.Links.Related)}
	meta := relationships.AppInfoLocalizations.Meta
	if len(linkages) == 0 {
		return &asc.AppInfoLocalizationsResponse{Data: []asc.Resource[asc.AppInfoLocalizationAttributes]{}, Links: links, Meta: meta}
	}
	if len(rawIncluded) == 0 {
		return nil
	}

	var rawItems []json.RawMessage
	if err := json.Unmarshal(rawIncluded, &rawItems); err != nil {
		return nil
	}
	byID := make(map[string]asc.Resource[asc.AppInfoLocalizationAttributes], len(rawItems))
	for _, rawItem := range rawItems {
		var item asc.Resource[asc.AppInfoLocalizationAttributes]
		if err := json.Unmarshal(rawItem, &item); err != nil {
			continue
		}
		if item.Type == asc.ResourceTypeAppInfoLocalizations && strings.TrimSpace(item.ID) != "" {
			byID[item.ID] = item
		}
	}

	matched := make([]asc.Resource[asc.AppInfoLocalizationAttributes], 0, len(linkages))
	for _, linkage := range linkages {
		if linkage.Type != asc.ResourceTypeAppInfoLocalizations {
			return nil
		}
		item, ok := byID[linkage.ID]
		if !ok {
			return nil
		}
		matched = append(matched, item)
	}
	return &asc.AppInfoLocalizationsResponse{Data: matched, Links: links, Meta: meta}
}

// resolveLocalizationsVersionString resolves a version string on the app.
// Without a platform it searches every platform and asks for --platform when
// the version string exists on more than one.
func resolveLocalizationsVersionString(ctx context.Context, d *shared.Deps, client *asc.Client, appID, version, platform string) (string, error) {
	appID = strings.TrimSpace(appID)
	opts := []asc.AppStoreVersionsOption{
		asc.WithAppStoreVersionsVersionStrings([]string{version}),
		asc.Limit[asc.AppStoreVersionsOption](200),
	}
	if platform != "" {
		opts = append(opts, asc.WithAppStoreVersionsPlatforms([]string{platform}))
	}
	resp, err := client.GetAppStoreVersions(ctx, appID, opts...)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", fmt.Errorf("empty app store versions response")
	}
	pageHasNext := strings.TrimSpace(resp.Links.Next) != ""
	if len(resp.Data) == 0 && !pageHasNext {
		description := fmt.Sprintf("version %q", version)
		if platform != "" {
			description += fmt.Sprintf(" and platform %q", platform)
		}
		notFound := shared.WithAppStoreVersionNotFoundDiagnostics(ctx, client, appID, version, platform, shared.NewErrorWithCause(
			fmt.Errorf("app store version not found for %s", description),
			asc.ErrNotFound,
		))
		if id, _, _, ok := shared.ListedAppStoreVersion(notFound); ok {
			return id, nil
		}
		return "", notFound
	}
	if len(resp.Data) > 1 || pageHasNext {
		ambiguous := shared.AmbiguousAppStoreVersionError(version, platform, resp.Data, "--platform", "--version")
		if pageHasNext {
			ambiguous = shared.MarkAmbiguousSelectionSample(ambiguous)
		}
		usageKind := shared.UsageErrorOther
		var selection *shared.AmbiguousSelectionError
		if errors.As(ambiguous, &selection) && selection.Flag == "--platform" {
			usageKind = shared.UsageErrorMissingRequired
		}
		return "", d.AmbiguousUsageErrorWithKind(ambiguous, usageKind)
	}
	candidate := resp.Data[0]
	if candidate.Type != asc.ResourceTypeAppStoreVersions {
		return "", fmt.Errorf("expected resource type %q, got %q when resolving version %q", asc.ResourceTypeAppStoreVersions, candidate.Type, version)
	}
	candidateID := strings.TrimSpace(candidate.ID)
	if candidateID == "" {
		return "", fmt.Errorf("app store version lookup returned an empty ID for version %q", version)
	}
	requestedVersion := strings.TrimSpace(version)
	returnedVersion := strings.TrimSpace(candidate.Attributes.VersionString)
	if returnedVersion != requestedVersion {
		return "", fmt.Errorf("app store version lookup returned version %q for requested version %q", returnedVersion, requestedVersion)
	}
	if platform != "" && !strings.EqualFold(strings.TrimSpace(string(candidate.Attributes.Platform)), strings.TrimSpace(platform)) {
		return "", fmt.Errorf("app store version lookup returned platform %q for requested platform %q", candidate.Attributes.Platform, platform)
	}
	return candidateID, nil
}

func appStoreVersionLocalizationsScopedURL(nextValue string) (string, string, error) {
	parsed, err := url.Parse(nextValue)
	if err != nil {
		return "", "", fmt.Errorf("--next is not a valid version localizations URL: %w", err)
	}
	parts := strings.Split(parsed.Path, "/")
	if len(parts) != 5 || parts[0] != "" || parts[1] != "v1" || parts[2] != "appStoreVersions" || parts[4] != "appStoreVersionLocalizations" {
		return "", "", fmt.Errorf("--next must target /v1/appStoreVersions/{id}/appStoreVersionLocalizations")
	}
	versionID := parts[3]
	if versionID == "" || versionID == "." || versionID == ".." || strings.Contains(versionID, "%") {
		return "", "", fmt.Errorf("--next must contain an app store version ID")
	}
	scopedURL, err := asc.ScopedContinuationURL(nextValue, fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", versionID))
	if err != nil {
		return "", "", err
	}
	return scopedURL, versionID, nil
}

func appInfoLocalizationsScopedURL(nextValue string) (string, string, error) {
	parsed, err := url.Parse(nextValue)
	if err != nil {
		return "", "", fmt.Errorf("--next is not a valid app-info localizations URL: %w", err)
	}
	parts := strings.Split(parsed.Path, "/")
	if len(parts) != 5 || parts[0] != "" || parts[1] != "v1" || parts[2] != "appInfos" || parts[4] != "appInfoLocalizations" {
		return "", "", fmt.Errorf("--next must target /v1/appInfos/{id}/appInfoLocalizations")
	}
	appInfoID := parts[3]
	if appInfoID == "" || appInfoID == "." || appInfoID == ".." || strings.Contains(appInfoID, "%") {
		return "", "", fmt.Errorf("--next must contain an app info ID")
	}
	scopedURL, err := asc.ScopedContinuationURL(nextValue, fmt.Sprintf("/v1/appInfos/%s/appInfoLocalizations", appInfoID))
	if err != nil {
		return "", "", err
	}
	return scopedURL, appInfoID, nil
}

// versionLocalizationIncludeList reports the relationships the App Store
// version localizations endpoint accepts for include.
func versionLocalizationIncludeList() []string {
	return []string{"appStoreVersion", "appScreenshotSets", "appPreviewSets", "searchKeywords", "placements"}
}

// LocalizationsDownloadCommand returns the download localizations subcommand.
func newLocalizationsDownloadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("download", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version", "appStoreVersions", "App Store version ID")
	shared.BindFlagAlias(fs, "version-id", "version")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	shared.BindFlagAlias(fs, "app-id", "app")
	appInfoID := shared.BindResourceIDFlag(fs, "app-info", "appInfos", "App Info ID (implies --type app-info)")
	shared.BindFlagAlias(fs, "app-info-id", "app-info")
	locType := fs.String("type", shared.LocalizationTypeVersion, "Localization type: version (default) or app-info")
	locale := fs.String("locale", "", "Filter by locale(s), comma-separated")
	path := fs.String("path", "localizations", "Output path (directory or .strings file)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", "Start from a links.next URL")
	fs.Bool("paginate", false, "Fetch all pages (always on; kept for compatibility)")
	shared.AllowBlankFlags(fs, "locale")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "download",
		ShortUsage: "asc localizations download [flags]",
		ShortHelp:  "Download localizations to .strings files.",
		LongHelp: `Download localizations to .strings files.

Every page of localizations is fetched, so all matching locales are written.

Examples:
  asc localizations download --version "VERSION_ID" --path "./localizations"
  asc localizations download --app "APP_ID" --type app-info --path "./localizations"
  asc localizations download --version "VERSION_ID" --locale "en-US" --path "en-US.strings"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "localizations download", 200, nextConflicts(*locale)...); err != nil {
				return err
			}

			normalizedType, err := shared.NormalizeLocalizationType(*locType)
			if err != nil {
				return d.UsageErr(fmt.Errorf("localizations download: %w", err))
			}
			if normalizedType == shared.LocalizationTypeAppInfo && shared.FlagProvided(fs, "version") {
				return versionRequiresVersionTypeError(d, fs)
			}
			if normalizedType, err = typeImpliedByAppInfo(d, fs, normalizedType, "download"); err != nil {
				return err
			}

			locales := shared.SplitCSV(*locale)
			pageLimit := *limit
			if pageLimit == 0 {
				pageLimit = 200
			}

			switch normalizedType {
			case shared.LocalizationTypeVersion:
				resolvedVersionID := strings.TrimSpace(*versionID)
				if resolvedVersionID == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --version is required for version localizations")
					return shared.MissingRequiredUsageError("--version")
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("localizations download: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()
				appSelector := d.ResolveAppSelector(*appID)
				requestCtx = asc.WithNoRedirectReads(requestCtx)
				if appSelector.Value != "" {
					_, ownedVersion, resolveErr := shared.ResolveAppStoreVersionForRead(requestCtx, client, appSelector, resolvedVersionID, "")
					if resolveErr != nil {
						if diagnostic, ok := shared.DiagnosticFromError(resolveErr); ok && diagnostic.Parameter == "--version-id" {
							resolveErr = shared.WithDiagnostic(resolveErr, diagnostic.Code, "--version")
						}
						return fmt.Errorf("localizations download: verify version ownership: %w", resolveErr)
					}
					resolvedVersionID = ownedVersion.ID
				}

				nextValue := strings.TrimSpace(*next)
				if nextValue != "" {
					expectedPath := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", url.PathEscape(resolvedVersionID))
					validatedNextURL, nextErr := client.ValidateNoRedirectReadContinuation(requestCtx, nextValue, expectedPath)
					if nextErr != nil {
						return d.UsageErr(fmt.Errorf("localizations download: %w", nextErr))
					}
					nextValue = validatedNextURL
				}

				opts := []asc.AppStoreVersionLocalizationsOption{
					asc.Limit[asc.AppStoreVersionLocalizationsOption](pageLimit),
					asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextValue),
				}
				if len(locales) > 0 {
					opts = append(opts, asc.WithAppStoreVersionLocalizationLocales(locales))
				}

				firstPage, err := client.GetAppStoreVersionLocalizations(requestCtx, resolvedVersionID, opts...)
				if err != nil {
					return fmt.Errorf("localizations download: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					expectedPath := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", url.PathEscape(resolvedVersionID))
					scopedNextURL, nextErr := client.ValidateNoRedirectReadContinuation(ctx, nextURL, expectedPath)
					if nextErr != nil {
						return nil, nextErr
					}
					return client.GetAppStoreVersionLocalizations(ctx, resolvedVersionID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](scopedNextURL))
				})
				if err != nil {
					return fmt.Errorf("localizations download: %w", err)
				}

				aggregated, ok := resp.(*asc.AppStoreVersionLocalizationsResponse)
				if !ok {
					return fmt.Errorf("localizations download: unexpected pagination response type")
				}

				files, err := shared.WriteVersionLocalizationStrings(*path, aggregated.Data)
				if err != nil {
					return fmt.Errorf("localizations download: %w", err)
				}

				result := asc.LocalizationDownloadResult{
					Type:       normalizedType,
					VersionID:  resolvedVersionID,
					OutputPath: *path,
					Files:      files,
				}

				return d.PrintOutput(&result, *output.Output, *output.Pretty)
			case shared.LocalizationTypeAppInfo:
				appSelector := d.ResolveAppSelector(*appID)
				resolvedAppID := appSelector.Value
				nextValue := strings.TrimSpace(*next)
				if resolvedAppID == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --app is required for app-info localizations")
					return shared.MissingRequiredUsageError("--app")
				}
				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("localizations download: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				appInfo := strings.TrimSpace(*appInfoID)
				resolvedAppID = ""
				if app := appSelector.ForRead(appInfo, nextValue); app.Value != "" {
					resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, app)
					if err != nil {
						return fmt.Errorf("localizations: resolve app: %w", err)
					}
				}
				requestCtx = asc.WithNoRedirectReads(requestCtx)

				nextURLValue := nextValue
				if nextValue != "" {
					scopedNextURL, nextInfoID, nextErr := appInfoLocalizationsScopedURL(nextValue)
					if nextErr != nil {
						return d.UsageErr(fmt.Errorf("localizations download: %w", nextErr))
					}
					nextURLValue = scopedNextURL
					if appInfo != "" && appInfo != nextInfoID {
						return d.InvalidUsageErrorf("localizations download: --app-info %q does not match the --next target %q", appInfo, nextInfoID)
					}
					appInfo, err = d.ResolveAppInfoIDWithFlag(requestCtx, client, resolvedAppID, nextInfoID, "--app-info")
					if err != nil {
						return fmt.Errorf("localizations download: %w", err)
					}
				} else {
					appInfo, err = d.ResolveAppInfoIDWithFlag(requestCtx, client, resolvedAppID, appInfo, "--app-info")
					if err != nil {
						return withAppInfoIDNotFoundRecovery(fmt.Errorf("localizations download: %w", err), *appInfoID)
					}
				}
				if resolvedAppID == "" {
					if resolvedAppID, err = shared.ReadAppInfoAppID(requestCtx, client, appInfo); err != nil {
						return withAppInfoIDNotFoundRecovery(fmt.Errorf("localizations download: %w", err), *appInfoID)
					}
				}

				opts := []asc.AppInfoLocalizationsOption{
					asc.Limit[asc.AppInfoLocalizationsOption](pageLimit),
					asc.NextURL[asc.AppInfoLocalizationsOption](nextURLValue),
				}
				if len(locales) > 0 {
					opts = append(opts, asc.WithAppInfoLocalizationLocales(locales))
				}

				firstPage, err := client.GetAppInfoLocalizations(requestCtx, appInfo, opts...)
				if err != nil {
					return fmt.Errorf("localizations download: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					scopedNextURL, nextInfoID, nextErr := appInfoLocalizationsScopedURL(nextURL)
					if nextErr != nil {
						return nil, nextErr
					}
					if nextInfoID != appInfo {
						return nil, fmt.Errorf("--next target %q does not match selected app info %q", nextInfoID, appInfo)
					}
					return client.GetAppInfoLocalizations(ctx, appInfo, asc.NextURL[asc.AppInfoLocalizationsOption](scopedNextURL))
				})
				if err != nil {
					return fmt.Errorf("localizations download: %w", err)
				}

				aggregated, ok := resp.(*asc.AppInfoLocalizationsResponse)
				if !ok {
					return fmt.Errorf("localizations download: unexpected pagination response type")
				}

				files, err := shared.WriteAppInfoLocalizationStrings(*path, aggregated.Data)
				if err != nil {
					return fmt.Errorf("localizations download: %w", err)
				}

				result := asc.LocalizationDownloadResult{
					Type:       normalizedType,
					AppID:      resolvedAppID,
					AppInfoID:  appInfo,
					OutputPath: *path,
					Files:      files,
				}

				return d.PrintOutput(&result, *output.Output, *output.Pretty)
			default:
				return fmt.Errorf("localizations download: unsupported type %q", normalizedType)
			}
		},
	}
}

// LocalizationsUploadCommand returns the upload localizations subcommand.
func newLocalizationsUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("upload", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version", "appStoreVersions", "App Store version ID")
	shared.BindFlagAlias(fs, "version-id", "version")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	shared.BindFlagAlias(fs, "app-id", "app")
	appInfoID := shared.BindResourceIDFlag(fs, "app-info", "appInfos", "App Info ID (implies --type app-info)")
	shared.BindFlagAlias(fs, "app-info-id", "app-info")
	locType := fs.String("type", shared.LocalizationTypeVersion, "Localization type: version (default) or app-info")
	locale := shared.OnceCSVFlag(fs, "locale", "", "Filter by locale(s), comma-separated")
	path := fs.String("path", "", "Input path (directory or .strings file)")
	dryRun := fs.Bool("dry-run", false, "Validate file without uploading")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "upload",
		ShortUsage: "asc localizations upload [flags]",
		ShortHelp:  "Upload localizations from .strings files.",
		LongHelp: `Upload localizations from .strings files.

Examples:
  asc localizations upload --version "VERSION_ID" --path "./localizations"
  asc localizations upload --app "APP_ID" --type app-info --path "./localizations"
  asc localizations upload --version "VERSION_ID" --locale "en-US" --path "en-US.strings"
  asc localizations upload --version "VERSION_ID" --path "./localizations" --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*path) == "" {
				return d.RequiredFlag("--path")
			}

			normalizedType, err := shared.NormalizeLocalizationType(*locType)
			if err != nil {
				return d.UsageErr(fmt.Errorf("localizations upload: %w", err))
			}
			if normalizedType, err = ResolveUploadType(d, fs, normalizedType); err != nil {
				return err
			}

			if err := d.RejectBlankFlags(fs, "locale"); err != nil {
				return err
			}
			locales := shared.SplitCSV(*locale)

			switch normalizedType {
			case shared.LocalizationTypeVersion:
				if strings.TrimSpace(*versionID) == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --version is required for version localizations")
					return shared.MissingRequiredUsageError("--version")
				}
				if err := ValidateVersionIDForUpload(d, *versionID); err != nil {
					return err
				}

				valuesByLocale, err := shared.ReadLocalizationStrings(*path, locales)
				if err != nil {
					if shared.IsLocalizationInputError(err) {
						return d.UsageErr(err)
					}
					return fmt.Errorf("localizations upload: %w", err)
				}
				if err := shared.ValidateVersionLocalizationValueSet(valuesByLocale); err != nil {
					return d.UsageErr(err)
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("localizations upload: %w", err)
				}

				resolveCtx, resolveCancel := d.Timeout(ctx)
				resolvedVersionID, err := ResolveVersionIDForUpload(resolveCtx, d, client, strings.TrimSpace(*versionID), *appID)
				resolveCancel()
				if err != nil {
					return fmt.Errorf("localizations upload: %w", err)
				}

				submitOpts := shared.SubmitReadinessOptions{}
				if sharedVersionLocalizationValuesNeedUpdateContext(valuesByLocale) {
					readinessCtx, readinessCancel := d.Timeout(ctx)
					submitOpts = shared.ResolveSubmitReadinessOptionsForVersionBestEffort(readinessCtx, client, resolvedVersionID, "", "")
					readinessCancel()
				}
				results, warnings, err := d.UploadPrevalidatedVersionLocalizationsWithWarnings(ctx, client, resolvedVersionID, valuesByLocale, *dryRun, submitOpts)
				if err != nil && len(results) == 0 {
					if shared.IsLocalizationInputError(err) {
						return d.UsageErr(err)
					}
					return fmt.Errorf("localizations upload: %w", err)
				}
				uploadErr := err

				result := asc.LocalizationUploadResult{
					Type:      normalizedType,
					VersionID: resolvedVersionID,
					DryRun:    *dryRun,
					InputPath: strings.TrimSpace(*path),
					Results:   results,
				}
				shared.FinalizeLocalizationUploadResult(&result, "localizations upload")

				if err := d.PrintOutputWithRenderers(
					&result, *output.Output, *output.Pretty,
					func() error { return d.RenderLocalizationUploadResult(&result, false) },
					func() error { return d.RenderLocalizationUploadResult(&result, true) },
				); err != nil {
					return err
				}
				if err := shared.PrintSubmitReadinessCreateWarnings(d.IO.ErrOut, warnings); err != nil {
					return err
				}
				if uploadErr != nil || result.FailureArtifactError != "" {
					return localizationUploadReportedError(result.Failed, uploadErr, result.FailureArtifactError)
				}
				return nil
			case shared.LocalizationTypeAppInfo:
				appSelector := d.ResolveAppSelector(*appID)
				resolvedAppID := appSelector.Value
				if resolvedAppID == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --app is required for app-info localizations")
					return shared.MissingRequiredUsageError("--app")
				}
				valuesByLocale, err := shared.ReadLocalizationStrings(*path, locales)
				if err != nil {
					if shared.IsLocalizationInputError(err) {
						return d.UsageErr(err)
					}
					return fmt.Errorf("localizations upload: %w", err)
				}
				if err := shared.ValidateAppInfoLocalizationValueSet(valuesByLocale); err != nil {
					return d.UsageErr(err)
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("localizations upload: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
				cancel()
				if err != nil {
					return fmt.Errorf("localizations upload: resolve app: %w", err)
				}

				appInfo, err := shared.RetryReadWithFreshTimeoutWith(ctx, d, func(resolveCtx context.Context) (string, error) {
					return d.ResolveOwnedAppInfoID(resolveCtx, client, resolvedAppID, strings.TrimSpace(*appInfoID))
				})
				if err != nil {
					return withAppInfoIDNotFoundRecovery(fmt.Errorf("localizations upload: %w", err), *appInfoID)
				}

				results, err := shared.UploadAppInfoLocalizations(ctx, client, appInfo, valuesByLocale, *dryRun)
				if err != nil && len(results) == 0 {
					if shared.IsLocalizationInputError(err) {
						return d.UsageErr(err)
					}
					return fmt.Errorf("localizations upload: %w", err)
				}
				uploadErr := err

				result := asc.LocalizationUploadResult{
					Type:      normalizedType,
					AppID:     resolvedAppID,
					AppInfoID: appInfo,
					DryRun:    *dryRun,
					InputPath: strings.TrimSpace(*path),
					Results:   results,
				}
				shared.FinalizeLocalizationUploadResult(&result, "localizations upload")

				if err := d.PrintOutputWithRenderers(
					&result, *output.Output, *output.Pretty,
					func() error { return d.RenderLocalizationUploadResult(&result, false) },
					func() error { return d.RenderLocalizationUploadResult(&result, true) },
				); err != nil {
					return err
				}
				if uploadErr != nil || result.FailureArtifactError != "" {
					return localizationUploadReportedError(result.Failed, uploadErr, result.FailureArtifactError)
				}
				return nil
			default:
				return fmt.Errorf("localizations upload: unsupported type %q", normalizedType)
			}
		},
	}
}

func localizationUploadReportedError(failed int, uploadErr error, artifactError string) error {
	message := fmt.Sprintf("localizations upload: %d locale(s) failed", failed)
	if uploadErr != nil {
		message += ": " + uploadErr.Error()
	}
	if strings.TrimSpace(artifactError) != "" {
		message += "; write failure artifact: " + artifactError
	}
	cause := shared.KeepReadOnlyRefusal(nil, uploadErr)
	if cause == nil {
		cause = firstJoinedError(uploadErr)
		if _, ok := errors.AsType[*shared.MutationOutcomeUnknownError](uploadErr); ok {
			if cause == nil {
				cause = uploadErr
			} else if _, already := errors.AsType[*shared.MutationOutcomeUnknownError](cause); !already {
				cause = &shared.MutationOutcomeUnknownError{Err: cause}
			}
			for _, tokenFailure := range []error{asc.ErrBearerTokenExpired, asc.ErrInvalidBearerToken, asc.ErrBearerTokenRenewal} {
				if errors.Is(uploadErr, tokenFailure) && !errors.Is(cause, tokenFailure) {
					cause = errors.Join(cause, tokenFailure)
				}
			}
		}
	}
	return shared.NewReportedError(shared.NewBatchWriteError(message, cause))
}

func firstJoinedError(err error) error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, item := range joined.Unwrap() {
			if item != nil {
				return item
			}
		}
	}
	return err
}

func sharedVersionLocalizationValuesNeedUpdateContext(valuesByLocale map[string]map[string]string) bool {
	for _, values := range valuesByLocale {
		if strings.TrimSpace(values["whatsNew"]) == "" {
			return true
		}
	}
	return false
}

const (
	platformValuesHint  = "Pass IOS, MAC_OS, TV_OS, or VISION_OS for --platform."
	appInfoPlatformHint = "Omit --platform for --type app-info, or use --type version to select a version by platform."
)

type localizationPlatformFlag struct {
	value              string
	provided, conflict bool
}

func (p *localizationPlatformFlag) String() string { return p.value }
func (p *localizationPlatformFlag) Get() any       { return p.value }

func (p *localizationPlatformFlag) Set(raw string) error {
	value := strings.ToUpper(strings.TrimSpace(raw))
	if p.provided && value != p.value {
		p.conflict = true
	}
	p.value = value
	p.provided = true
	return nil
}

func (p *localizationPlatformFlag) checkConflict(d *shared.Deps) error {
	if !p.conflict {
		return nil
	}
	err := shared.WithJSONRecoveryHint(d.UsageError("--platform has conflicting values"),
		"Pass a single --platform to select the version.")
	return shared.WithDiagnostic(err, shared.DiagnosticConflictingPlatforms, "--platform")
}

func normalizeLocalizationVersionSelector(d *shared.Deps, version, appID, platform string) (string, error) {
	isVersionString := shared.IsAppStoreVersionString(version)
	if isVersionString && strings.TrimSpace(d.ResolveAppID(appID)) == "" {
		return "", shared.WithDiagnostic(d.MissingUsageError("--app is required (or set ASC_APP_ID) when --version is a version string; otherwise pass an App Store version ID from asc versions list --app APP_ID"), shared.DiagnosticRequiredInputMissing, "--app")
	}
	if strings.TrimSpace(platform) == "" {
		return "", nil
	}
	if !isVersionString {
		err := shared.WithJSONRecoveryHint(d.UsageError("--platform requires a version string with --app; a version ID already names one platform, so drop --platform"), "Omit --platform when using a version ID, or pass --app APP_ID and a version string with --platform.")
		return "", shared.WithDiagnostic(err, shared.DiagnosticPlatformWithVersionID, "--platform")
	}
	normalized, err := shared.NormalizeAppStoreVersionPlatform(platform)
	if err != nil {
		return "", shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
	}
	return normalized, nil
}

// ResolveVersionIDForMutation resolves a version selector and verifies that a
// selected app owns an explicit version ID before a localization write.
// Without a selected app, a version ID remains a supported standalone
// selector.
func ResolveVersionIDForMutation(ctx context.Context, d *shared.Deps, client *asc.Client, version, appID, platform string) (string, error) {
	version = strings.TrimSpace(version)
	appSelector := d.ResolveAppSelector(appID)
	requestCtx := asc.WithNoRedirectReads(ctx)
	if shared.IsAppStoreVersionString(version) {
		ownerAppID, err := shared.ResolveScopedAppID(requestCtx, client, appSelector)
		if err != nil {
			return "", fmt.Errorf("resolve selected app: %w", err)
		}
		return resolveLocalizationsVersionString(requestCtx, d, client, ownerAppID, version, platform)
	}
	return resolveOwnedLocalizationVersionID(requestCtx, client, appSelector, version)
}

func resolveOwnedLocalizationVersionID(ctx context.Context, client *asc.Client, appSelector shared.AppSelector, version string) (string, error) {
	if appSelector.Value == "" {
		return version, nil
	}
	ownerAppID, err := shared.ResolveScopedAppID(ctx, client, appSelector)
	if err != nil {
		return "", fmt.Errorf("verify version ownership: %w", err)
	}
	if _, err := shared.ResolveOwnedAppStoreVersionByID(ctx, client, ownerAppID, version, ""); err != nil {
		if diagnostic, ok := shared.DiagnosticFromError(err); ok && diagnostic.Parameter == "--version-id" {
			err = shared.WithDiagnostic(err, diagnostic.Code, "--version")
		}
		return "", fmt.Errorf("verify version ownership: %w", withVersionIDNotFoundRecovery(err, version))
	}
	return version, nil
}

// ResolveVersionIDForUpload keeps localization uploads on their documented
// resource-ID contract while applying the selected-app ownership check.
func ResolveVersionIDForUpload(ctx context.Context, d *shared.Deps, client *asc.Client, version, appID string) (string, error) {
	if err := ValidateVersionIDForUpload(d, version); err != nil {
		return "", err
	}
	version = strings.TrimSpace(version)
	return resolveOwnedLocalizationVersionID(asc.WithNoRedirectReads(ctx), client, d.ResolveAppSelector(appID), version)
}

// ValidateVersionIDForUpload preserves the upload command's resource-ID
// contract without creating a client or making a request for a version string.
func ValidateVersionIDForUpload(d *shared.Deps, version string) error {
	version = strings.TrimSpace(version)
	if strings.Contains(version, ".") && shared.IsAppStoreVersionString(version) {
		return d.UsageError("--version expects an App Store version ID; pass an ID from asc versions list")
	}
	return nil
}

// ResolveUploadType applies --app-info to an upload's localization type and
// refuses a target the type does not write to.
func ResolveUploadType(d *shared.Deps, fs *flag.FlagSet, locType string) (string, error) {
	if locType == shared.LocalizationTypeAppInfo && shared.FlagProvided(fs, "version") {
		return "", versionRequiresVersionTypeError(d, fs)
	}
	return typeImpliedByAppInfo(d, fs, locType, "upload")
}

const versionAndAppInfoHint shared.JSONHint = "--version selects version localizations and --app-info selects app-info localizations. For app-info, drop --version and pass --app APP_ID --app-info APP_INFO_ID --type app-info. For a version, drop --app-info and any --type app-info."

func versionRequiresVersionTypeError(d *shared.Deps, fs *flag.FlagSet) error {
	hint := shared.JSONHint("Pass --type version with --version, or use --app and optional --app-info with --type app-info.")
	if shared.FlagProvided(fs, "app-info") {
		hint = versionAndAppInfoHint
	}
	return shared.WithDiagnostic(
		d.WithUsageHint(d.UsageError("--version requires --type version"), hint),
		shared.DiagnosticConflictingInput,
		"--version",
	)
}

// typeImpliedByAppInfo selects app-info localizations for --app-info given
// without --type and --version, and refuses --app-info for a version.
func typeImpliedByAppInfo(d *shared.Deps, fs *flag.FlagSet, locType, action string) (string, error) {
	if locType != shared.LocalizationTypeVersion || !shared.FlagProvided(fs, "app-info") {
		return locType, nil
	}
	if shared.FlagProvided(fs, "type", "version") {
		return "", appInfoRequiresAppInfoTypeError(d, fs, action)
	}
	return shared.LocalizationTypeAppInfo, d.RejectBlankFlags(fs, "app-info")
}

func appInfoRequiresAppInfoTypeError(d *shared.Deps, fs *flag.FlagSet, action string) error {
	hint := shared.JSONHint("Pass --type app-info (with --app APP_ID) to " + action + " app-info localizations, or omit --app-info to " + action + " version localizations.")
	if shared.FlagProvided(fs, "version") {
		hint = versionAndAppInfoHint
	}
	return shared.WithDiagnostic(
		d.WithUsageHint(d.UsageError("--app-info requires --type app-info"), hint),
		shared.DiagnosticConflictingInput,
		"--app-info",
	)
}

func withAppInfoIDNotFoundRecovery(err error, appInfoID string) error {
	if strings.TrimSpace(appInfoID) == "" {
		return err
	}
	return shared.WithNotFoundRecovery(
		err,
		"--app-info",
		"--app-info takes an App Info ID (not an App Store version ID or localization ID). Omit --app-info to auto-select it, or list valid IDs with asc apps info list --app APP_ID --output json.",
	)
}

func withVersionIDNotFoundRecovery(err error, versionID string) error {
	if strings.TrimSpace(versionID) == "" {
		return err
	}
	return shared.WithNotFoundRecovery(
		err,
		"--version",
		"--version takes an App Store version ID (or a version string like 1.2.3 with --app). List version IDs with asc versions list --app APP_ID --output json.",
	)
}
