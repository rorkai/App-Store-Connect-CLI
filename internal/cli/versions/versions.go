package versions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/builds"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

func NewVersionsCommand(d *shared.Deps) *ffcli.Command {
	viewCmd := newVersionsViewCommand(d)

	return &ffcli.Command{
		Name:       "versions",
		ShortUsage: "asc versions <subcommand> [flags]",
		ShortHelp:  "Manage App Store versions.",
		LongHelp: `Manage App Store versions.

Examples:
  asc versions list --app "123456789"
  asc versions list --app "123456789" --platform IOS --state READY_FOR_REVIEW
  asc versions next --app "123456789" --platform IOS
  asc versions view --version-id "VERSION_ID" --include-build --include-submission
  asc versions create --app "123456789" --version "2.0.0" --platform IOS
  asc versions create --app "123456789" --version "2.4.0" --copy-metadata-from "2.3.2"
  asc versions update --version-id "VERSION_ID" --release-type MANUAL
  asc versions attach-build --version-id "VERSION_ID" --build-id "BUILD_ID"
  asc versions attach-build --app "123456789" --version "2.0.0" --build-number "45"
  asc versions release --version-id "VERSION_ID" --confirm
  asc versions phased-release view --version-id "VERSION_ID"
  asc versions rating-reset view --version-id "VERSION_ID"`,
		UsageFunc: d.VisibleUsageFunc,
		Subcommands: []*ffcli.Command{
			newVersionsListCommand(d),
			newVersionsNextCommand(d),
			viewCmd,
			newVersionsRelationshipsCommand(d),
			newVersionsExperimentsV2Command(d),
			newVersionsCustomerReviewsCommand(d),
			newVersionsAppClipDefaultExperienceCommand(d),
			newVersionsCreateCommand(d),
			newVersionsUpdateCommand(d),
			newVersionsDeleteCommand(d),
			newVersionsAttachBuildCommand(d),
			newVersionsReleaseCommand(d),
			newPhasedReleaseCommand(d),
			webcli.NewVersionRatingResetCommand(d),
			newVersionsPromotionsCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func newVersionsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions list", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID)")
	shared.BindFlagAlias(fs, "app-id", "app")
	version := fs.String("version", "", "Filter by version string (comma-separated)")
	platform := fs.String("platform", "", "Filter by platform: IOS, MAC_OS, TV_OS, VISION_OS (comma-separated)")
	state := fs.String("state", "", "Filter by state (comma-separated)")
	fields := shared.BindOnceCSVFlag(fs, "fields", "Version fields to return, comma-separated: "+strings.Join(shared.IncludedResourceFields("appStoreVersions"), ", "))
	shared.BindFlagAlias(fs, "version-fields", "fields")
	include := shared.BindOnceCSVFlag(fs, "include", "Include related resources: "+strings.Join(appStoreVersionsIncludeList(), ", "))
	includedFields := shared.BindIncludedFieldFlags(fs, appStoreVersionIncludedResources)
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	latest := fs.Bool("latest", false, "Keep only the newest version per platform by createdDate (fetches all pages)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc versions list [flags]",
		ShortHelp:  "List app store versions for an app.",
		LongHelp: `List app store versions for an app.

App Store Connect reports a live version under two state attributes:
appVersionState READY_FOR_DISTRIBUTION and the deprecated appStoreState
READY_FOR_SALE. Apple fills them inconsistently: some live versions report
only READY_FOR_DISTRIBUTION, and versions that were later replaced can still
report READY_FOR_SALE. --state filters on one attribute per command and
cannot mix the two spellings, so no single --state value finds every live
version.

--latest fetches every page and keeps only the newest version per platform by
createdDate. With --state READY_FOR_DISTRIBUTION it returns the live version
on each platform where Apple reports appVersionState. To also find a live
version that reports only READY_FOR_SALE, list --state READY_FOR_SALE with
--paginate rather than --latest, skip results whose appVersionState is
present and is not READY_FOR_DISTRIBUTION, and keep the newest version left
on each platform across both lists.

Use --include to return related resources in the same response instead of
issuing a follow-up request per version. Included review-detail passwords are
redacted by default; use --include-sensitive to print them explicitly.

Use --fields to select version attributes. Included relationships are retained.

Examples:
  asc versions list --app "123456789"
  asc versions list --app "123456789" --fields "versionString,appVersionState"
  asc versions list --app "123456789" --version "1.0.0"
  asc versions list --app "123456789" --platform IOS --state READY_FOR_REVIEW
  asc versions list --app "123456789" --state READY_FOR_DISTRIBUTION --latest
  asc versions list --app "123456789" --state READY_FOR_SALE --paginate
  asc versions list --app "123456789" --include "build,appStoreVersionSubmission"
  asc versions list --app "123456789" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "versions list", 200, "version", "platform", "state", "fields"); err != nil {
				return err
			}
			if *latest && strings.TrimSpace(*next) != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("versions list: --latest fetches all pages itself and cannot be combined with --next"), shared.DiagnosticConflictingInput, "--next")
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" && strings.TrimSpace(*next) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			platforms, err := shared.NormalizeAppStoreVersionPlatforms(*platform)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions list: %w", err)), shared.DiagnosticInvalidInput, "--platform")
			}
			states, err := shared.NormalizeAppStoreVersionStates(*state)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions list: %w", err)), shared.DiagnosticInvalidInput, "--state")
			}
			if err := shared.ValidateAppStoreVersionStateFilterCombination(states); err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions list: %w", err)), shared.DiagnosticInvalidInput, "--state")
			}

			includeValues, err := normalizeAppStoreVersionsInclude(include.String())
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions list: %w", err)), shared.DiagnosticInvalidInput, "--include")
			}
			if len(includeValues) > 0 && strings.TrimSpace(*next) != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("versions list: --next cannot be combined with --include"), shared.DiagnosticConflictingInput, "--include")
			}
			if err := d.RejectBlankFlags(fs, "fields"); err != nil {
				return err
			}
			fieldValues, err := shared.NormalizeSelection(fields.String(), shared.IncludedResourceFields("appStoreVersions"), "--fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("versions list: %w", err))
			}
			if *latest && fields.Provided() && (!slices.Contains(fieldValues, "platform") || !slices.Contains(fieldValues, "createdDate")) {
				return shared.WithDiagnostic(d.InvalidUsageError("versions list: --latest compares platform and createdDate; add both to --fields"), shared.DiagnosticConflictingInput, "--fields")
			}
			included, err := includedFields.Resolve("versions list", *next, includeValues)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("versions list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if strings.TrimSpace(*next) == "" {
				resolvedAppID, err = shared.ResolveAppIDWithLookup(requestCtx, client, resolvedAppID)
				if err != nil {
					return fmt.Errorf("versions list: %w", err)
				}
			}

			opts := []asc.AppStoreVersionsOption{
				asc.Limit[asc.AppStoreVersionsOption](*limit),
				asc.WithAppStoreVersionsPlatforms(platforms),
				asc.WithAppStoreVersionsVersionStrings(shared.SplitCSV(*version)),
				asc.WithAppStoreVersionsStates(states),
				asc.WithAppStoreVersionsFields(fieldValues),
				asc.WithAppStoreVersionsInclude(includeValues),
				asc.WithIncludedFields[asc.AppStoreVersionsOption](included),
				asc.NextURL[asc.AppStoreVersionsOption](*next),
			}

			if *paginate || *latest {
				// Use the caller's page size when provided; otherwise request the
				// largest page to keep automatic pagination efficient.
				paginateOpts := opts
				if *limit == 0 {
					paginateOpts = append(paginateOpts, asc.Limit[asc.AppStoreVersionsOption](200))
				}
				firstPage, err := client.GetAppStoreVersions(requestCtx, resolvedAppID, paginateOpts...)
				if err != nil {
					return versionsListAppNotFound(fmt.Errorf("versions list: failed to fetch: %w", err))
				}

				// Fetch all remaining pages
				versions, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppStoreVersions(ctx, resolvedAppID, asc.NextURL[asc.AppStoreVersionsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("versions list: %w", err)
				}
				versionsResponse, ok := versions.(*asc.AppStoreVersionsResponse)
				if !ok {
					return fmt.Errorf("versions list: unexpected paginated response type %T", versions)
				}
				if *latest {
					selected, err := latestVersionsPerPlatform(versionsResponse.Data)
					if err != nil {
						return fmt.Errorf("versions list: %w", err)
					}
					included, err := latestVersionsIncluded(selected, versionsResponse.Included)
					if err != nil {
						return fmt.Errorf("versions list: %w", err)
					}
					selectedResponse := &asc.AppStoreVersionsResponse{Data: selected, Included: included}
					if *includeSensitive {
						shared.WarnIncludeSensitive(d.IO.ErrOut, true)
					} else {
						selectedResponse, err = asc.RedactAppStoreReviewDetailIncludesInListResponse(selectedResponse)
						if err != nil {
							return fmt.Errorf("versions list: %w", err)
						}
					}
					result := &asc.AppStoreVersionsLatestResult{
						Items:      selected,
						Included:   selectedResponse.Included,
						TotalCount: len(selected),
						HasMore:    false,
					}
					return d.PrintOutput(result, *output.Output, *output.Pretty)
				}
				return printAppStoreVersionsList(d, versionsResponse, *includeSensitive, *output.Output, *output.Pretty)
			}

			versions, err := client.GetAppStoreVersions(requestCtx, resolvedAppID, opts...)
			if err != nil {
				return versionsListAppNotFound(fmt.Errorf("versions list: %w", err))
			}

			return printAppStoreVersionsList(d, versions, *includeSensitive, *output.Output, *output.Pretty)
		},
	}
}

func versionsListAppNotFound(err error) error {
	if !asc.IsMissingResourceOfType(err, "apps") {
		return err
	}
	return shared.WithNotFoundRecovery(err, "--app", "--app takes the app's numeric ID, bundle ID or exact name. List your apps with asc apps list --output json and use a data[].id.")
}

// latestVersionsPerPlatform keeps the newest version per platform by
// createdDate; the API reports historical versions with live-looking states,
// so recency has to be derived rather than filtered.
func latestVersionsPerPlatform(data []asc.Resource[asc.AppStoreVersionAttributes]) ([]asc.Resource[asc.AppStoreVersionAttributes], error) {
	type selectedVersion struct {
		index       int
		createdDate time.Time
	}

	newest := map[string]selectedVersion{}
	order := []string{}
	for index, version := range data {
		createdDate, err := time.Parse(time.RFC3339, strings.TrimSpace(version.Attributes.CreatedDate))
		if err != nil {
			return nil, fmt.Errorf("version %q has invalid createdDate %q: %w", version.ID, version.Attributes.CreatedDate, err)
		}
		platform := string(version.Attributes.Platform)
		current, seen := newest[platform]
		if !seen {
			newest[platform] = selectedVersion{index: index, createdDate: createdDate}
			order = append(order, platform)
			continue
		}
		if createdDate.After(current.createdDate) {
			newest[platform] = selectedVersion{index: index, createdDate: createdDate}
		}
	}
	result := make([]asc.Resource[asc.AppStoreVersionAttributes], 0, len(order))
	for _, platform := range order {
		result = append(result, data[newest[platform].index])
	}
	return result, nil
}

func latestVersionsIncluded(selected []asc.Resource[asc.AppStoreVersionAttributes], included json.RawMessage) (json.RawMessage, error) {
	if len(included) == 0 {
		return nil, nil
	}

	type linkage struct {
		Type asc.ResourceType `json:"type"`
		ID   string           `json:"id"`
	}
	linked := map[linkage]struct{}{}
	for _, version := range selected {
		if len(version.Relationships) == 0 {
			continue
		}
		var relationships map[string]struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(version.Relationships, &relationships); err != nil {
			return nil, fmt.Errorf("decode selected version %q relationships: %w", version.ID, err)
		}
		for _, relationship := range relationships {
			raw := bytes.TrimSpace(relationship.Data)
			if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
				continue
			}
			if raw[0] == '[' {
				var items []linkage
				if err := json.Unmarshal(raw, &items); err != nil {
					return nil, fmt.Errorf("decode selected version %q relationship linkage: %w", version.ID, err)
				}
				for _, item := range items {
					linked[item] = struct{}{}
				}
				continue
			}
			var item linkage
			if err := json.Unmarshal(raw, &item); err != nil {
				return nil, fmt.Errorf("decode selected version %q relationship linkage: %w", version.ID, err)
			}
			linked[item] = struct{}{}
		}
	}

	var resources []json.RawMessage
	if err := json.Unmarshal(included, &resources); err != nil {
		return nil, fmt.Errorf("decode included resources: %w", err)
	}
	filtered := make([]json.RawMessage, 0, len(resources))
	for _, resource := range resources {
		var item linkage
		if err := json.Unmarshal(resource, &item); err != nil {
			return nil, fmt.Errorf("decode included resource: %w", err)
		}
		if _, ok := linked[item]; ok {
			filtered = append(filtered, resource)
		}
	}
	encoded, err := json.Marshal(filtered)
	if err != nil {
		return nil, fmt.Errorf("encode selected included resources: %w", err)
	}
	return encoded, nil
}

func printAppStoreVersionsList(d *shared.Deps, versions *asc.AppStoreVersionsResponse, includeSensitive bool, output string, pretty bool) error {
	if includeSensitive {
		shared.WarnIncludeSensitive(d.IO.ErrOut, true)
		return d.PrintOutput(versions, output, pretty)
	}
	safe, err := asc.RedactAppStoreReviewDetailIncludesInListResponse(versions)
	if err != nil {
		return fmt.Errorf("versions list: %w", err)
	}
	return d.PrintOutput(safe, output, pretty)
}

func newVersionsViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions view", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID")
	shared.BindFlagAlias(fs, "id", "version-id")
	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID (or ASC_APP_ID)")
	versionString := fs.String("version", "", "Version string used with --app")
	platform := fs.String("platform", "IOS", "Platform used with --app and --version: IOS, MAC_OS, TV_OS, VISION_OS")
	includeBuild := fs.Bool("include-build", false, "Include attached build information")
	includeSubmission := fs.Bool("include-submission", false, "Include submission information")
	include := fs.String("include", "", "Include related resources: "+strings.Join(appStoreVersionIncludeList(), ", "))
	includedFields := shared.BindIncludedFieldFlags(fs, appStoreVersionIncludedResources)
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc versions view (--version-id \"VERSION_ID\" | --app \"APP_ID\" --version \"1.2.3\") [flags]",
		ShortHelp:  "View details for an app store version.",
		LongHelp: `View details for an app store version.

Examples:
  asc versions view --version-id "VERSION_ID"
  asc versions view --app "123456789" --version "1.2.3"
  asc versions view --app "123456789" --version "1.2.3" --platform MAC_OS
  asc versions view --version-id "VERSION_ID" --include build
  asc versions view --version-id "VERSION_ID" --include-build --include-submission
  asc versions view --version-id "VERSION_ID" --include "ageRatingDeclaration,appStoreReviewDetail"

View prints Apple's appStoreVersions envelope, including all returned attributes.
--include-build is equivalent to --include build; --include-submission is
equivalent to --include appStoreVersionSubmission.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedID := strings.TrimSpace(*versionID)
			directIDRequested := false
			lookupRequested := false
			fs.Visit(func(parsed *flag.Flag) {
				switch parsed.Name {
				case "version-id":
					directIDRequested = true
				case "version", "platform":
					lookupRequested = true
				}
			})
			if directIDRequested && lookupRequested {
				return shared.WithDiagnostic(d.InvalidUsageError("--version-id cannot be combined with --version or --platform"), shared.DiagnosticConflictingInput, "--version-id")
			}
			if trimmedID == "" && !lookupRequested && !shared.FlagProvided(fs, "app") {
				return d.RequiredFlag("--version-id")
			}

			resolvedAppID := ""
			resolvedPlatform := ""
			trimmedVersion := strings.TrimSpace(*versionString)
			if trimmedID == "" {
				if trimmedVersion == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --version is required when resolving by app")
					return shared.MissingRequiredUsageError("--version")
				}
				resolvedAppID = strings.TrimSpace(d.ResolveAppID(*appID))
				if resolvedAppID == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
					return shared.MissingRequiredUsageError("--app")
				}
				var err error
				resolvedPlatform, err = shared.NormalizeAppStoreVersionPlatform(*platform)
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions view: %w", err)), shared.DiagnosticInvalidInput, "--platform")
				}
			}

			includeValues, err := normalizeAppStoreVersionInclude(*include)
			if err != nil {
				return d.UsageErr(fmt.Errorf("versions view: %w", err))
			}
			if len(includeValues) > 0 && (*includeBuild || *includeSubmission) {
				return shared.WithDiagnostic(d.InvalidUsageError("--include cannot be used with --include-build or --include-submission"), shared.DiagnosticConflictingInput, "--include")
			}
			if *includeBuild {
				includeValues = append(includeValues, "build")
			}
			if *includeSubmission {
				includeValues = append(includeValues, "appStoreVersionSubmission")
			}
			included, err := includedFields.Resolve("versions view", "", includeValues)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("versions view: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			if trimmedID == "" {
				trimmedID, _, err = shared.ResolveAppStoreVersionIDAndStateForReadWithFlag(requestCtx, client, resolvedAppID, trimmedVersion, resolvedPlatform, "--version-id", shared.VersionAndPlatformRetryCommand)
				if err != nil {
					return fmt.Errorf("versions view: resolve version: %w", err)
				}
			} else if app := strings.TrimSpace(*appID); app != "" {
				typedAppID, err := shared.ResolveAppIDWithExactLookup(requestCtx, client, app)
				if err != nil {
					return fmt.Errorf("versions view: %w", err)
				}
				if _, err := shared.ResolveOwnedAppStoreVersionByID(requestCtx, client, typedAppID, trimmedID, ""); err != nil {
					return fmt.Errorf("versions view: %w", shared.WithAppStoreVersionIDRecovery(err))
				}
			}

			apiIncludes, includeAgeRating := splitCompatAppStoreVersionIncludes(includeValues)
			var versionResp *asc.AppStoreVersionResponse
			if len(apiIncludes) > 0 {
				versionResp, err = client.GetAppStoreVersion(requestCtx, trimmedID, asc.WithAppStoreVersionInclude(apiIncludes), asc.WithIncludedFields[asc.AppStoreVersionOption](included))
			} else {
				versionResp, err = client.GetAppStoreVersion(requestCtx, trimmedID)
			}
			if err != nil {
				if directIDRequested {
					err = shared.WithAppStoreVersionIDRecovery(err)
				}
				return fmt.Errorf("versions view: %w", err)
			}

			if includeAgeRating {
				ageRatingResp, err := client.GetAgeRatingDeclarationForAppStoreVersion(requestCtx, trimmedID)
				if err != nil {
					return fmt.Errorf("versions view: %w", err)
				}
				if err := appendAgeRatingDeclarationInclude(versionResp, ageRatingResp); err != nil {
					return fmt.Errorf("versions view: %w", err)
				}
			}

			if *includeSensitive {
				shared.WarnIncludeSensitive(d.IO.ErrOut, true)
				return d.PrintOutput(versionResp, *output.Output, *output.Pretty)
			}
			safe, err := asc.RedactAppStoreReviewDetailIncludesInSingleResponse(versionResp)
			if err != nil {
				return fmt.Errorf("versions view: %w", err)
			}
			return d.PrintOutput(safe, *output.Output, *output.Pretty)
		},
	}
}

func newVersionsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions create", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID (or ASC_APP_ID)")
	versionString := fs.String("version", "", "Version string (e.g., 1.0.0) (required)")
	platform := fs.String("platform", "IOS", "Platform: IOS, MAC_OS, TV_OS, VISION_OS")
	copyright := fs.String("copyright", "", "Copyright text (e.g., '2026 My Company')")
	releaseType := fs.String("release-type", "", "Release type: MANUAL, AFTER_APPROVAL, SCHEDULED")
	earliestReleaseDate := fs.String("earliest-release-date", "", "Earliest release date as a full hour (ISO 8601, e.g., 2026-02-01T08:00:00+00:00); applies only to SCHEDULED releases and sets --release-type SCHEDULED when omitted")
	reviewType := fs.String("review-type", "", "Review type: APP_STORE, NOTARIZATION")
	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID to attach to the version")
	copyMetadataFrom := fs.String("copy-metadata-from", "", "Copy localization metadata from this source version string or version ID")
	copyFields := shared.BindOnceCSVFlag(fs, "copy-fields", "Comma-separated metadata fields to copy: description, keywords, marketingUrl, promotionalText, supportUrl, whatsNew")
	excludeFields := shared.BindOnceCSVFlag(fs, "exclude-fields", "Comma-separated metadata fields to exclude from copy")
	ifExists := shared.BindIfExistsFlag(fs, shared.IfExistsSkip, shared.IfExistsUpdate)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc versions create [flags]",
		ShortHelp:  "Create a new app store version.",
		LongHelp: `Create a new app store version.

Examples:
  asc versions create --app "123456789" --version "2.0.0"
  asc versions create --app "123456789" --version "2.0.0" --platform IOS
  asc versions create --app "123456789" --version "2.0.0" --copyright "2026 My Company" --release-type MANUAL
  asc versions create --app "123456789" --version "2.0.0" --release-type SCHEDULED --earliest-release-date "2026-02-01T08:00:00+00:00"
  asc versions create --app "123456789" --version "2.0.0" --review-type NOTARIZATION
  asc versions create --app "123456789" --version "2.0.0" --build-id "BUILD_ID"
  asc versions create --app "123456789" --version "2.4.0" --platform IOS --copy-metadata-from "2.3.2"
  asc versions create --app "123456789" --version "2.4.0" --copy-metadata-from "2.3.2" --copy-fields "description,keywords,supportUrl" --exclude-fields "whatsNew"
  asc versions create --app "123456789" --version "2.0.0" --if-exists skip
  asc versions create --app "123456789" --version "2.0.0" --copyright "2026 My Company" --if-exists update

--if-exists controls what happens when App Store Connect answers 409 because
the version already exists for that platform. fail (default) returns the
error. skip reads the existing version back, exits 0, and reports
"action":"skipped" without changing it. update applies --copyright,
--release-type, --earliest-release-date, and --review-type to the existing
version with asc versions update, attaches --build-id with asc versions
attach-build, and reports "action":"updated";
--copy-metadata-from still runs against the existing version. Apple rejects a
bad --build-id with a 409 that does not say the version exists, so update
with --build-id also looks the version up after that 409 and, when it finds
it, reports the attach error. Any other 409 keeps failing. --build-id cannot
be combined with skip, which would leave the build unattached.

A new version usually starts with the screenshots of the previous one, and
--copy-metadata-from copies only text. Before you upload screenshots, see what
is there with asc screenshots list --version-id "VERSION_ID"; an upload without
--replace adds to them.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*versionString) == "" {
				return d.RequiredFlag("--version")
			}

			normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(*platform)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions create: %w", err)), shared.DiagnosticInvalidInput, "--platform")
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			copyMetadataFromValue := strings.TrimSpace(*copyMetadataFrom)
			copyFieldsValue, err := normalizeVersionMetadataCopyFields(copyFields.String(), "--copy-fields")
			if err != nil {
				return d.UsageErr(err)
			}
			excludeFieldsValue, err := normalizeVersionMetadataCopyFields(excludeFields.String(), "--exclude-fields")
			if err != nil {
				return d.UsageErr(err)
			}
			if copyMetadataFromValue == "" && (len(copyFieldsValue) > 0 || len(excludeFieldsValue) > 0) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --copy-metadata-from is required when using --copy-fields or --exclude-fields")
				return shared.MissingRequiredUsageError("--copy-metadata-from")
			}

			selectedCopyFields := []string(nil)
			if copyMetadataFromValue != "" {
				if err := d.RejectBlankFlags(fs, "copy-fields", "exclude-fields"); err != nil {
					return err
				}
				selectedCopyFields, err = resolveVersionMetadataCopyFields(copyFieldsValue, excludeFieldsValue)
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticConflictingInput, "--exclude-fields")
				}
			}

			normalizedReleaseType, err := shared.NormalizeAppStoreVersionReleaseType(*releaseType)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions create: %w", err)), shared.DiagnosticInvalidInput, "--release-type")
			}

			earliestReleaseDateValue, err := shared.ValidateEarliestReleaseDate(d, "versions create", *earliestReleaseDate)
			if err != nil {
				return err
			}
			normalizedReleaseType, err = releaseTypeForEarliestReleaseDate(d, "versions create", normalizedReleaseType, earliestReleaseDateValue)
			if err != nil {
				return err
			}

			normalizedReviewType, err := normalizeAppStoreVersionReviewType(*reviewType)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions create: %w", err)), shared.DiagnosticInvalidInput, "--review-type")
			}

			ifExistsMode, err := d.ParseIfExistsMode(*ifExists, shared.IfExistsSkip, shared.IfExistsUpdate)
			if err != nil {
				return err
			}

			buildIDValue := *buildID
			if buildIDValue == "" {
				buildIDSet := shared.FlagProvided(fs, "build-id")
				if buildIDSet {
					return shared.WithDiagnostic(d.InvalidUsageError("--build-id must not be empty"), shared.DiagnosticInvalidInput, "--build-id")
				}
			}
			if buildIDValue != "" && ifExistsMode == shared.IfExistsSkip {
				return shared.WithDiagnostic(
					d.InvalidUsageError("--build-id cannot be used with --if-exists skip, which leaves an existing version unchanged; use --if-exists update"),
					shared.DiagnosticConflictingInput,
					"--if-exists",
				)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("versions create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.AppStoreVersionCreateAttributes{
				Platform:      asc.Platform(normalizedPlatform),
				VersionString: strings.TrimSpace(*versionString),
			}
			if *copyright != "" {
				attrs.Copyright = *copyright
			}
			if normalizedReleaseType != "" {
				attrs.ReleaseType = normalizedReleaseType
			}
			if earliestReleaseDateValue != "" {
				attrs.EarliestReleaseDate = earliestReleaseDateValue
			}
			if normalizedReviewType != "" {
				attrs.ReviewType = normalizedReviewType
			}

			if copyMetadataFromValue != "" {
				if err := shared.RequireVersionMetadataCopySource(requestCtx, client, resolvedAppID, normalizedPlatform, copyMetadataFromValue, ""); err != nil {
					exists := false
					if ifExistsMode == shared.IfExistsSkip {
						// An existing version is left as it is, without a copy.
						_, exists, _ = findExistingAppStoreVersion(requestCtx, client, resolvedAppID, attrs.VersionString, normalizedPlatform)
					}
					if !exists {
						return fmt.Errorf("versions create: %w", err)
					}
				}
			}
			resp, err := client.CreateAppStoreVersionWithBuild(requestCtx, resolvedAppID, attrs, buildIDValue)
			action := asc.IdempotentWriteActionCreated
			copyMetadata := copyMetadataFromValue != ""
			conflictHandled := false
			if err != nil {
				readBackFailed := false
				existsCodes := versionsCreateExistsCodes
				if buildIDValue != "" && ifExistsMode == shared.IfExistsUpdate {
					existsCodes = versionsCreateWithBuildExistsCodes
				}
				existing, handled, resolveErr := shared.ResolveIfExistsConflict(ifExistsMode, err, existsCodes, func() (*asc.AppStoreVersionResponse, bool, error) {
					found, ok, lookupErr := findExistingAppStoreVersion(requestCtx, client, resolvedAppID, attrs.VersionString, normalizedPlatform)
					readBackFailed = lookupErr != nil && !asc.IsNotFound(lookupErr)
					return found, ok, lookupErr
				})
				if resolveErr != nil {
					// An unhandled conflict comes back as Apple's original
					// error. Explain it from the platform's current versions
					// unless the read-back already failed, in which case
					// another read is unlikely to help.
					if !readBackFailed {
						resolveErr = shared.WithAppStoreVersionCreateConflictDiagnostics(requestCtx, client, resolvedAppID, attrs.VersionString, normalizedPlatform, resolveErr)
						resolveErr = withCreateConflictFallbackHint(resolveErr)
						resolveErr = withCreateHeldBuildHint(requestCtx, client, buildIDValue, attrs.VersionString, normalizedPlatform, resolveErr)
					}
					return fmt.Errorf("versions create: %w", resolveErr)
				}
				if !handled {
					return fmt.Errorf("versions create: %w", err)
				}
				resp = existing
				action = asc.IdempotentWriteActionSkipped
				// skip leaves the existing version untouched, including its
				// localization metadata. update still carries the metadata
				// forward onto the existing version.
				copyMetadata = copyMetadata && ifExistsMode == shared.IfExistsUpdate
				if ifExistsMode == shared.IfExistsUpdate {
					updateAttrs := asc.AppStoreVersionUpdateAttributes{}
					if *copyright != "" {
						updateAttrs.Copyright = copyright
					}
					if normalizedReleaseType != "" {
						updateAttrs.ReleaseType = &normalizedReleaseType
					}
					if earliestReleaseDateValue != "" {
						updateAttrs.EarliestReleaseDate = &earliestReleaseDateValue
					}
					if normalizedReviewType != "" {
						updateAttrs.ReviewType = &normalizedReviewType
					}
					changesAttributes := updateAttrs.Copyright != nil || updateAttrs.ReleaseType != nil || updateAttrs.EarliestReleaseDate != nil || updateAttrs.ReviewType != nil
					if copyMetadata && (changesAttributes || buildIDValue != "") {
						// Refuse a copy onto itself before changing the version.
						if err := shared.RequireVersionMetadataCopySource(requestCtx, client, resolvedAppID, normalizedPlatform, copyMetadataFromValue, existing.Data.ID); err != nil {
							return fmt.Errorf("versions create: %w", err)
						}
					}
					if changesAttributes {
						updated, updateErr := client.UpdateAppStoreVersionWithBuild(requestCtx, existing.Data.ID, updateAttrs, buildIDValue)
						if updateErr != nil {
							if buildIDValue != "" {
								return fmt.Errorf("versions create: update existing version %s with build %s: %w", existing.Data.ID, buildIDValue, updateErr)
							}
							return fmt.Errorf("versions create: update existing version %s: %w", existing.Data.ID, updateErr)
						}
						resp = updated
						action = asc.IdempotentWriteActionUpdated
					} else if buildIDValue != "" {
						if attachErr := client.AttachBuildToVersion(requestCtx, existing.Data.ID, buildIDValue); attachErr != nil {
							return fmt.Errorf("versions create: attach build %s to existing version %s: %w", buildIDValue, existing.Data.ID, attachErr)
						}
						action = asc.IdempotentWriteActionUpdated
					}
				}
				conflictHandled = true
			}

			var copySummary *asc.AppStoreVersionMetadataCopySummary
			if action != asc.IdempotentWriteActionSkipped {
				warnVersionSettingsDiffer(d.IO.ErrOut, resp.Data.ID, asc.AppStoreVersionUpdateAttributes{
					Copyright:           &attrs.Copyright,
					ReleaseType:         &attrs.ReleaseType,
					EarliestReleaseDate: &attrs.EarliestReleaseDate,
					ReviewType:          &attrs.ReviewType,
				}, resp.Data.Attributes)
			}

			printReceipt := func() error {
				buildVersion, buildNumber := "", ""
				if buildIDValue != "" {
					readCtx, readCancel := d.Timeout(ctx)
					defer readCancel()
					buildVersion, buildNumber = readAttachedBuild(readCtx, client, buildIDValue)
				}
				receipt := asc.IdempotentWriteReceipt{}
				if ifExistsMode != shared.IfExistsFail {
					receipt = asc.IdempotentWriteReceipt{
						AlreadyExists: action != asc.IdempotentWriteActionCreated,
						Action:        action,
					}
				}

				result := &asc.AppStoreVersionDetailResult{
					ID:                     resp.Data.ID,
					VersionString:          resp.Data.Attributes.VersionString,
					Platform:               string(resp.Data.Attributes.Platform),
					State:                  shared.ResolveAppStoreVersionState(resp.Data.Attributes),
					BuildID:                buildIDValue,
					BuildVersion:           buildVersion,
					BuildNumber:            buildNumber,
					Copyright:              resp.Data.Attributes.Copyright,
					ReleaseType:            resp.Data.Attributes.ReleaseType,
					ReviewType:             resp.Data.Attributes.ReviewType,
					EarliestReleaseDate:    resp.Data.Attributes.EarliestReleaseDate,
					IdempotentWriteReceipt: receipt,
					MetadataCopy:           copySummary,
					Data:                   asc.ResourceData{Type: asc.ResourceTypeAppStoreVersions, ID: resp.Data.ID},
				}

				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}
			if copyMetadata {
				copyCtx := ctx
				if d.ResolveTimeout(shared.RequestTimeoutSetting, 0) > 0 {
					copyCtx = requestCtx
				}
				copySummary, err = copyVersionMetadataFromSource(
					copyCtx,
					client,
					resolvedAppID,
					normalizedPlatform,
					copyMetadataFromValue,
					resp.Data.ID,
					selectedCopyFields,
				)
				if copySummary != nil && len(copySummary.WhatsNewLocales) > 0 && !slices.Contains(copyFieldsValue, "whatsNew") {
					fmt.Fprintf(d.IO.ErrOut, "Note: What's New was copied from %s (%s); to write the text for %s: asc localizations update --app %q --version %q --locale LOCALE --whats-new TEXT\n",
						copyMetadataFromValue, strings.Join(copySummary.WhatsNewLocales, ", "), attrs.VersionString, resolvedAppID, resp.Data.ID)
				}
				if err != nil {
					err = fmt.Errorf("versions create: %w", err)
					if action == asc.IdempotentWriteActionCreated {
						err = fmt.Errorf("%w; version %s was created as %s, and --if-exists update copies the metadata onto it", err, attrs.VersionString, resp.Data.ID)
					} else if copySummary != nil && copySummary.CopiedFieldUpdates > 0 {
						action = asc.IdempotentWriteActionUpdated
					}
					if action == asc.IdempotentWriteActionSkipped {
						return err
					}
					if printErr := printReceipt(); printErr != nil {
						return errors.Join(err, printErr)
					}
					return shared.NewReportedError(err)
				}
				if len(copySummary.SkippedLocales) > 0 {
					fmt.Fprintf(d.IO.ErrOut, "Warning: skipped source locales not enabled on destination: %s\n", strings.Join(copySummary.SkippedLocales, ", "))
				}
				// The copy PATCHes the existing version's localizations, so a
				// copy that changed something makes the resolved conflict an
				// update even when the version resource itself had nothing to
				// PATCH. A copy that changed nothing leaves the version
				// untouched and keeps the skipped receipt honest.
				if conflictHandled && copySummary.CopiedFieldUpdates > 0 {
					action = asc.IdempotentWriteActionUpdated
				}
			}

			if conflictHandled {
				fmt.Fprintf(d.IO.ErrOut, "versions create: version %s (%s, %s) already exists as %s; %s (--if-exists %s)\n",
					attrs.VersionString, normalizedPlatform, resolvedAppID, resp.Data.ID, ifExistsOutcomeText(action), ifExistsMode)
			}

			return printReceipt()
		},
	}
}

// versionsCreateExistsCodes lists the Apple 409 codes that mean the version
// string is already taken on POST /v1/appStoreVersions. Apple answers the
// duplicate with ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE on the
// /data/attributes/versionString pointer ("The version number has been
// previously used."). Live against app 6759231657 on 2026-09-15 that code
// arrives as the *second* entry of the errors[] array, behind
// ENTITY_ERROR.RELATIONSHIP.INVALID ("You cannot create a new version of the
// App in the current state."), so shared.IsIfExistsConflict matches every code
// in the response. A 409 that carries only the relationship rejection, or
// STATE_ERROR.*, is not an existence conflict and keeps failing (except the
// relationship rejection under --build-id with update, below); so does a
// duplicate whose read-back finds no such version string.
var versionsCreateExistsCodes = []string{"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE"}

// versionsCreateWithBuildExistsCodes applies to --build-id with --if-exists
// update. Live on 2026-11-03, a POST naming a build Apple rejects, for a
// version string that already existed in PREPARE_FOR_SUBMISSION, came back as
// a 409 with ENTITY_ERROR.RELATIONSHIP.INVALID alone and no DUPLICATE entry.
// The read-back still decides: when it finds the version, the update path's
// attach reports the build error; when it does not, Apple's 409 stands.
var versionsCreateWithBuildExistsCodes = []string{"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE", "ENTITY_ERROR.RELATIONSHIP.INVALID"}

// findExistingAppStoreVersion reads back the version a 409 conflict referred
// to, keyed by version string and platform. It reports found=false when the
// app has no such version so the caller can surface the original conflict.
func findExistingAppStoreVersion(ctx context.Context, client *asc.Client, appID, versionString, platform string) (*asc.AppStoreVersionResponse, bool, error) {
	versions, err := client.GetAppStoreVersions(
		ctx, appID,
		asc.WithAppStoreVersionsVersionStrings([]string{versionString}),
		asc.WithAppStoreVersionsPlatforms([]string{platform}),
		asc.Limit[asc.AppStoreVersionsOption](10),
	)
	if err != nil {
		return nil, false, err
	}
	for _, candidate := range versions.Data {
		if candidate.Attributes.VersionString == versionString && strings.EqualFold(string(candidate.Attributes.Platform), platform) {
			return &asc.AppStoreVersionResponse{Data: candidate}, true, nil
		}
	}
	return nil, false, nil
}

func withCreateConflictFallbackHint(createErr error) error {
	apiErr, ok := errors.AsType[*asc.APIError](createErr)
	if !ok || apiErr.StatusCode != http.StatusConflict || shared.JSONRecoveryHint(createErr) != "" {
		return createErr
	}
	const fallbackHint = "Check existing versions with `asc versions list --app APP_ID --platform PLATFORM` and reuse an existing version with `--if-exists skip` or `--if-exists update`, or rename an editable version with `asc versions update --version-id VERSION_ID --version VERSION`."
	return shared.WithRecoveryHints(createErr, fallbackHint, fallbackHint)
}

// withCreateHeldBuildHint names the version that already ships --build-id
// when App Store Connect refuses to create a version with that build: a build
// ships with one version only. The read is best effort; when it fails, finds
// no other version, or the build is on the requested version itself (which the
// version listing already explains), createErr is returned unchanged.
func withCreateHeldBuildHint(ctx context.Context, client *asc.Client, buildID, version, platform string, createErr error) error {
	apiErr, ok := errors.AsType[*asc.APIError](createErr)
	if buildID == "" || !ok || apiErr.StatusCode != http.StatusConflict {
		return createErr
	}
	holder, err := client.GetBuildAppStoreVersion(ctx, buildID)
	if err != nil {
		return createErr
	}
	attrs := holder.Data.Attributes
	if strings.TrimSpace(holder.Data.ID) == "" || (attrs.VersionString == version && string(attrs.Platform) == platform) {
		return createErr
	}
	state := strings.TrimSpace(attrs.AppVersionState)
	if state == "" {
		state = strings.TrimSpace(attrs.AppStoreState)
	}
	versionFlag, quotable := shared.ShellQuote(version)
	if !quotable {
		versionFlag = "VERSION"
	}
	return shared.WithDiagnostic(shared.WithRecoveryHints(createErr, fmt.Sprintf(
		"Build %s is already the build of version %s (%s, id %s), and a build ships with one version only. Retry without --build-id, or with a build no version uses (`asc builds list --app APP_ID --version %s`).",
		buildID, attrs.VersionString, state, holder.Data.ID, versionFlag,
	), "The --build-id build is already the build of another version, and a build ships with one version only. Retry without --build-id, or with a build no version uses: asc builds list --app APP_ID --version VERSION."), shared.DiagnosticResourceConflict, "--build-id")
}

func ifExistsOutcomeText(action string) string {
	if action == asc.IdempotentWriteActionUpdated {
		return "updated it in place"
	}
	return "left unchanged"
}

func newVersionsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions update", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (required)")
	shared.BindFlagAlias(fs, "id", "version-id")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact name: require --version-id to be this app's version before updating")
	copyright := fs.String("copyright", "", "Copyright text (e.g., '2026 My Company')")
	releaseType := fs.String("release-type", "", "Release type: MANUAL, AFTER_APPROVAL, SCHEDULED")
	reviewType := fs.String("review-type", "", "Review type: APP_STORE, NOTARIZATION")
	earliestReleaseDate := fs.String("earliest-release-date", "", "Earliest release date as a full hour (ISO 8601, e.g., 2026-02-01T08:00:00+00:00); applies only to SCHEDULED releases and sets --release-type SCHEDULED when omitted")
	versionString := fs.String("version", "", "Version string (e.g., 1.0.1)")
	var downloadable shared.OptionalBool
	fs.Var(&downloadable, "downloadable", "Download availability for this version on older operating systems and devices: true or false")
	var confirm shared.OptionalBool
	confirm.EnableBoolFlag()
	fs.Var(&confirm, "confirm", "Confirm making this version unavailable for download (required with --downloadable false)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc versions update [flags]",
		ShortHelp:  "Update an app store version.",
		LongHelp: `Update an app store version.

To attach a build, use asc versions attach-build.

--downloadable is the public App Store Connect API surface behind App Store
Connect's Last-Compatible Version Settings screen. It is tri-state: leaving it
unset sends nothing, so an unrelated update never changes download
availability. Setting it to false makes a previously released version
unavailable for download on older operating systems and devices, which is not
reversible from every state, so that direction requires --confirm.

Read the current value with asc versions list --app APP_ID --paginate --output
json or asc versions view --version-id VERSION_ID --output json; Apple omits
the attribute for versions that never carried the setting. --paginate matters
here because the oldest versions, the ones this setting usually targets, fall
past the first page.

This command does not change the build; use asc versions attach-build.

--app checks that --version-id belongs to that app before anything is sent;
a version of another app is refused.

Examples:
  asc versions update --version-id "VERSION_ID" --copyright "2026 My Company"
  asc versions update --app "APP_ID" --version-id "VERSION_ID" --copyright "2026 My Company"
  asc versions update --version-id "VERSION_ID" --release-type MANUAL
  asc versions update --version-id "VERSION_ID" --review-type NOTARIZATION
  asc versions update --version-id "VERSION_ID" --release-type SCHEDULED --earliest-release-date "2026-02-01T08:00:00+00:00"
  asc versions update --version-id "VERSION_ID" --version "1.0.1"
  asc versions update --version-id "VERSION_ID" --downloadable true
  asc versions update --version-id "VERSION_ID" --downloadable false --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*versionID) == "" {
				return d.RequiredFlag("--version-id")
			}

			normalizedReleaseType, err := shared.NormalizeAppStoreVersionReleaseType(*releaseType)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions update: %w", err)), shared.DiagnosticInvalidInput, "--release-type")
			}

			normalizedReviewType, err := normalizeAppStoreVersionReviewType(*reviewType)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(fmt.Errorf("versions update: %w", err)), shared.DiagnosticInvalidInput, "--review-type")
			}
			earliestReleaseDateValue, err := shared.ValidateEarliestReleaseDate(d, "versions update", *earliestReleaseDate)
			if err != nil {
				return err
			}
			normalizedReleaseType, err = releaseTypeForEarliestReleaseDate(d, "versions update", normalizedReleaseType, earliestReleaseDateValue)
			if err != nil {
				return err
			}
			versionStringValue := strings.TrimSpace(*versionString)
			if *versionString != "" && versionStringValue == "" {
				return shared.WithDiagnostic(d.InvalidUsageError("versions update: --version must not be empty"), shared.DiagnosticInvalidInput, "--version")
			}

			// Check that at least one update field is provided
			if *copyright == "" && normalizedReleaseType == "" && normalizedReviewType == "" && earliestReleaseDateValue == "" && versionStringValue == "" && !downloadable.IsSet() {
				return d.UpdateFlagRequired(fs, copyright, releaseType, reviewType, earliestReleaseDate, versionString, &downloadable)
			}

			// --confirm is tracked rather than read as a plain bool so an
			// explicit --confirm=false is rejected instead of silently
			// ignored, the same as a --confirm that was never needed.
			downloadableFalse := downloadable.IsSet() && !downloadable.Value()
			if downloadableFalse && (!confirm.IsSet() || !confirm.Value()) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required with --downloadable false because making a released version unavailable for download is not reversible from every state. No request was sent.")
				return shared.MissingRequiredUsageError("--confirm")
			}
			if confirm.IsSet() && !downloadableFalse {
				return shared.WithDiagnostic(d.UsageError("--confirm applies only to --downloadable false; remove it or pass --downloadable false"), shared.DiagnosticConflictingInput, "--confirm")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("versions update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if appValue := strings.TrimSpace(*appID); appValue != "" {
				resolvedAppID, err := shared.ResolveAppIDWithLookup(requestCtx, client, appValue)
				if err != nil {
					return fmt.Errorf("versions update: %w", err)
				}
				if _, err := shared.ResolveOwnedAppStoreVersionByID(requestCtx, client, resolvedAppID, strings.TrimSpace(*versionID), ""); err != nil {
					return fmt.Errorf("versions update: %w", err)
				}
			}

			attrs := asc.AppStoreVersionUpdateAttributes{}
			if *copyright != "" {
				attrs.Copyright = copyright
			}
			if normalizedReleaseType != "" {
				attrs.ReleaseType = &normalizedReleaseType
			}
			if normalizedReviewType != "" {
				attrs.ReviewType = &normalizedReviewType
			}
			if earliestReleaseDateValue != "" {
				attrs.EarliestReleaseDate = &earliestReleaseDateValue
			}
			if versionStringValue != "" {
				attrs.VersionString = &versionStringValue
			}
			if downloadable.IsSet() {
				value := downloadable.Value()
				attrs.Downloadable = &value
			}

			resp, err := client.UpdateAppStoreVersion(requestCtx, strings.TrimSpace(*versionID), attrs)
			if err != nil {
				return fmt.Errorf("versions update: %w", err)
			}

			warnVersionSettingsDiffer(d.IO.ErrOut, resp.Data.ID, attrs, resp.Data.Attributes)

			result := &asc.AppStoreVersionDetailResult{
				ID:                  resp.Data.ID,
				VersionString:       resp.Data.Attributes.VersionString,
				Platform:            string(resp.Data.Attributes.Platform),
				State:               shared.ResolveAppStoreVersionState(resp.Data.Attributes),
				Downloadable:        resp.Data.Attributes.Downloadable,
				Copyright:           resp.Data.Attributes.Copyright,
				ReleaseType:         resp.Data.Attributes.ReleaseType,
				ReviewType:          resp.Data.Attributes.ReviewType,
				EarliestReleaseDate: resp.Data.Attributes.EarliestReleaseDate,
				Data:                asc.ResourceData{Type: asc.ResourceTypeAppStoreVersions, ID: resp.Data.ID},
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func newVersionsDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "versions delete",
		Name:        "delete",
		ShortUsage:  "asc versions delete [flags]",
		ShortHelp:   "Delete an app store version.",
		LongHelp: `Delete an app store version.

App Store Connect may delete only an editable version of a platform that never
had a build. To use another version number instead, rename the version with
asc versions update --version-id VERSION_ID --version VERSION.

Examples:
  asc versions delete --version-id "VERSION_ID" --confirm`,
		IDFlag:            "version-id",
		IDUsage:           "App Store version ID (required)",
		IDType:            "appStoreVersions",
		ConfirmUsage:      "Confirm deletion (required)",
		DeleteErrorPrefix: "versions delete",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteAppStoreVersion(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AppStoreVersionDeleteResult{Deleted: true, VersionID: id}
		},
	})
}

func newVersionsAttachBuildCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions attach-build", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID)")
	version := fs.String("version", "", "App Store version string")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID")
	platform := fs.String("platform", "IOS", "Platform: IOS, MAC_OS, TV_OS, VISION_OS")
	build := builds.BindVersionBuildSelectorWith(d, fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "attach-build",
		ShortUsage: "asc versions attach-build [flags]",
		ShortHelp:  "Attach a build to an app store version.",
		LongHelp: `Attach a build to an app store version.

Select the version with --version-id, or with --app and --version (and
--platform). With --version-id, --build-number and --latest derive the
version's app, version string, and platform from that exact version resource,
so --app is optional. Select the build with --build-id, or with --build-number or
--latest, which only match builds of the version's app, version string, and
platform. A selected build must be VALID; --wait waits for processing first.
A build that is already attached is reported as attached without a write.
Right after an upload, prefer --build-number: --latest picks the newest build
App Store Connect lists, which can still be the previous upload.

To find the version and build IDs, list each resource for the app and use its
returned id field:
  asc versions list --app "APP_ID" --paginate --output json
  asc builds list --app "APP_ID" --paginate --output json

Examples:
  asc versions attach-build --version-id "VERSION_ID" --build-id "BUILD_ID"
  asc versions attach-build --version-id "VERSION_ID" --latest
  asc versions attach-build --version-id "VERSION_ID" --build-number "45"
  asc versions attach-build --app "123456789" --version "1.2.0" --build-number "45"
  asc versions attach-build --app "123456789" --version "1.2.0" --platform MAC_OS --latest
  asc versions attach-build --app "123456789" --version "1.2.0" --build-number "46" --wait --timeout 30m`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			versionValue := strings.TrimSpace(*version)
			versionIDValue := strings.TrimSpace(*versionID)
			if versionValue == "" && versionIDValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --version-id or --version is required")
				return shared.MissingRequiredUsageError("--version-id")
			}
			if versionValue != "" && versionIDValue != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("--version and --version-id are mutually exclusive"), shared.DiagnosticConflictingInput, "--version-id")
			}
			if err := build.Validate(); err != nil {
				return err
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})
			needsScope := versionValue != "" || build.NeedsScope() || visited["app"] || visited["platform"]
			appSelector := d.ResolveAppSelector(*appID)
			appValue := appSelector.Value
			if needsScope && versionIDValue == "" && appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required with --version, --platform, --build-number, or --latest unless --version-id is provided (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}
			requestedPlatform := ""
			if versionValue != "" || visited["platform"] {
				normalized, err := shared.NormalizeAppStoreVersionPlatform(*platform)
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
				}
				requestedPlatform = normalized
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("versions attach-build: %w", err)
			}

			resolvedVersionID := versionIDValue
			var scope builds.VersionBuildScope
			var (
				buildProof    *asc.BuildResponse
				buildProofErr error
				hasBuildProof bool
			)
			if needsScope {
				if explicitBuildID, ok := build.ExplicitBuildIDWithoutWait(); ok {
					parallelCtx, parallelCancel := context.WithCancel(ctx)
					var wg sync.WaitGroup
					wg.Add(2)
					go func() {
						defer wg.Done()
						resolvedVersionID, scope, err = resolveAttachBuildVersion(parallelCtx, d, client, appSelector, versionIDValue, versionValue, requestedPlatform)
						if err != nil {
							parallelCancel()
						}
					}()
					go func() {
						defer wg.Done()
						proofCtx, proofCancel := d.Timeout(parallelCtx)
						defer proofCancel()
						proofCtx = asc.WithNoRedirectReads(proofCtx)
						buildProof, buildProofErr = client.GetBuild(proofCtx, explicitBuildID, asc.WithBuildInclude([]string{"app", "preReleaseVersion"}))
						hasBuildProof = true
					}()
					wg.Wait()
					parallelCancel()
				} else {
					resolvedVersionID, scope, err = resolveAttachBuildVersion(ctx, d, client, appSelector, versionIDValue, versionValue, requestedPlatform)
				}
				if err != nil {
					return fmt.Errorf("versions attach-build: %w", err)
				}
			}

			buildCtx := ctx
			if needsScope {
				buildCtx = asc.WithNoRedirectReads(buildCtx)
			}
			buildID, err := build.Resolve(buildCtx, client, scope)
			if err != nil {
				return fmt.Errorf("versions attach-build: %w", err)
			}
			scope.BuildNumber = build.RequestedBuildNumber()

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			if needsScope {
				requestCtx = asc.WithNoRedirectReads(requestCtx)
				if !hasBuildProof {
					buildProof, buildProofErr = client.GetBuild(requestCtx, buildID, asc.WithBuildInclude([]string{"app", "preReleaseVersion"}))
				}
				scopeErr := builds.CheckVersionBuildResponse(buildProof, buildProofErr, buildID, scope)
				if !build.NeedsScope() {
					scopeErr = builds.ExplainBuildIDScopeMismatch(scopeErr)
				}
				if scopeErr != nil {
					return fmt.Errorf("versions attach-build: %w", scopeErr)
				}
			}

			// App Store Connect refuses to attach a build again once the version is
			// in review, so a build that is already there needs no write.
			linked, linkErr := client.GetAppStoreVersionBuildRelationship(requestCtx, resolvedVersionID)
			if linkErr == nil && linked.Data.ID == buildID {
				fmt.Fprintf(d.IO.ErrOut, "Build %s is already attached to version %s; nothing changed.\n", buildID, resolvedVersionID)
			} else if err := client.AttachBuildToVersion(requestCtx, resolvedVersionID, buildID); err != nil {
				err = fmt.Errorf("versions attach-build: %w", err)
				if !needsScope {
					// Apple answers a missing build with 409, so a 404 here is
					// the version.
					err = shared.WithAppStoreVersionIDRecovery(err)
				}
				return withAttachBuildConflictHint(requestCtx, client, resolvedVersionID, buildID, err)
			}

			buildVersion, buildNumber := attachedBuildNames(buildProof)
			if !needsScope {
				buildVersion, buildNumber = readAttachedBuild(requestCtx, client, buildID)
			}
			result := &asc.AppStoreVersionAttachBuildResult{
				VersionID:    resolvedVersionID,
				BuildID:      buildID,
				BuildVersion: buildVersion,
				BuildNumber:  buildNumber,
				Attached:     true,
				Data:         asc.ResourceData{Type: asc.ResourceTypeAppStoreVersions, ID: resolvedVersionID},
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// resolveAttachBuildVersion returns the version ID and the train its builds
// come from, checking that a --version-id belongs to the app.
func resolveAttachBuildVersion(ctx context.Context, d *shared.Deps, client *asc.Client, appSelector shared.AppSelector, versionID, version, platform string) (string, builds.VersionBuildScope, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	requestCtx = asc.WithNoRedirectReads(requestCtx)

	appID := ""
	var err error
	if appSelector.Value != "" {
		appID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
		if err != nil {
			return "", builds.VersionBuildScope{}, err
		}
	}
	if versionID == "" {
		versionID, err = shared.ResolveAppStoreVersionID(requestCtx, client, appID, version, platform)
		if err != nil {
			return "", builds.VersionBuildScope{}, err
		}
		versionData, err := shared.ResolveOwnedAppStoreVersionByID(requestCtx, client, appID, versionID, platform)
		if err != nil {
			return "", builds.VersionBuildScope{}, err
		}
		resolvedVersion := strings.TrimSpace(versionData.Attributes.VersionString)
		if resolvedVersion == "" {
			return "", builds.VersionBuildScope{}, fmt.Errorf("discovered app store version %q has no version string", versionID)
		}
		if resolvedVersion != strings.TrimSpace(version) {
			return "", builds.VersionBuildScope{}, fmt.Errorf("discovered app store version %q returned version string %q, not requested %q", versionID, resolvedVersion, strings.TrimSpace(version))
		}
		resolvedPlatform, err := shared.NormalizeAppStoreVersionPlatform(string(versionData.Attributes.Platform))
		if err != nil {
			return "", builds.VersionBuildScope{}, fmt.Errorf("discovered app store version %q has invalid platform: %w", versionID, err)
		}
		return versionID, builds.VersionBuildScope{AppID: appID, Version: resolvedVersion, Platform: resolvedPlatform}, nil
	}

	var versionData asc.Resource[asc.AppStoreVersionAttributes]
	resolvedPlatform := ""
	if appID == "" {
		versionData, appID, resolvedPlatform, err = resolveAttachBuildVersionByID(requestCtx, client, versionID, platform)
	} else {
		versionData, err = shared.ResolveOwnedAppStoreVersionByID(requestCtx, client, appID, versionID, platform)
		if err == nil {
			resolvedPlatform, err = shared.NormalizeAppStoreVersionPlatform(string(versionData.Attributes.Platform))
			if err != nil {
				err = fmt.Errorf("app store version %q has invalid platform: %w", versionID, err)
			}
		}
	}
	if err != nil {
		return "", builds.VersionBuildScope{}, err
	}
	versionString := strings.TrimSpace(versionData.Attributes.VersionString)
	if versionString == "" {
		return "", builds.VersionBuildScope{}, fmt.Errorf("app store version %q has no version string", versionID)
	}
	if !shared.IsAppStoreVersionString(versionString) {
		return "", builds.VersionBuildScope{}, fmt.Errorf("app store version %q has invalid version string %q", versionID, versionString)
	}
	return versionID, builds.VersionBuildScope{
		AppID:    appID,
		Version:  versionString,
		Platform: resolvedPlatform,
	}, nil
}

func resolveAttachBuildVersionByID(ctx context.Context, client *asc.Client, versionID, requestedPlatform string) (asc.Resource[asc.AppStoreVersionAttributes], string, string, error) {
	trimmedVersionID := strings.TrimSpace(versionID)
	if trimmedVersionID == "" {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, "", "", fmt.Errorf("version ID is %w", inputerror.ErrRequired)
	}
	resp, err := client.GetAppStoreVersion(ctx, trimmedVersionID, asc.WithAppStoreVersionInclude([]string{"app"}))
	if err != nil {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, "", "", err
	}
	if resp.Data.Type != asc.ResourceTypeAppStoreVersions {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, "", "", fmt.Errorf("expected resource type %q, got %q when reading app store version %q", asc.ResourceTypeAppStoreVersions, resp.Data.Type, trimmedVersionID)
	}
	if resp.Data.ID != trimmedVersionID {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, "", "", fmt.Errorf("expected app store version %q, got %q", trimmedVersionID, resp.Data.ID)
	}
	appID, err := asc.AppStoreVersionAppID(resp)
	if err != nil {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, "", "", err
	}
	resolvedPlatform, err := shared.NormalizeAppStoreVersionPlatform(string(resp.Data.Attributes.Platform))
	if err != nil {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, "", "", fmt.Errorf("app store version %q has invalid platform: %w", trimmedVersionID, err)
	}
	if requestedPlatform != "" && !strings.EqualFold(resolvedPlatform, requestedPlatform) {
		return asc.Resource[asc.AppStoreVersionAttributes]{}, "", "", fmt.Errorf("version %q is on platform %q, not %q", trimmedVersionID, resolvedPlatform, requestedPlatform)
	}
	return resp.Data, appID, resolvedPlatform, nil
}

// releaseTypeForEarliestReleaseDate returns SCHEDULED when a date is given
// without a release type, because App Store Connect ignores the date for any
// other release type.
func releaseTypeForEarliestReleaseDate(d *shared.Deps, command, releaseType, earliestReleaseDate string) (string, error) {
	if strings.TrimSpace(earliestReleaseDate) == "" || releaseType == "SCHEDULED" {
		return releaseType, nil
	}
	if releaseType != "" {
		return "", shared.WithDiagnostic(d.InvalidUsageErrorf("%s: --earliest-release-date requires --release-type SCHEDULED, got --release-type %s", command, releaseType), shared.DiagnosticConflictingInput, "--earliest-release-date")
	}
	fmt.Fprintln(d.IO.ErrOut, "Warning: release type set to SCHEDULED because --earliest-release-date was given")
	return "SCHEDULED", nil
}

func normalizeAppStoreVersionReviewType(value string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	switch {
	case value == "", normalized == "APP_STORE", normalized == "NOTARIZATION":
		return normalized, nil
	default:
		return "", fmt.Errorf("--review-type must be one of: APP_STORE, NOTARIZATION")
	}
}

func splitCompatAppStoreVersionIncludes(values []string) ([]string, bool) {
	apiIncludes := make([]string, 0, len(values))
	includeAgeRating := false
	for _, value := range values {
		if value == "ageRatingDeclaration" {
			includeAgeRating = true
			continue
		}
		apiIncludes = append(apiIncludes, value)
	}
	return apiIncludes, includeAgeRating
}

func appendAgeRatingDeclarationInclude(versionResp *asc.AppStoreVersionResponse, ageRatingResp *asc.AgeRatingDeclarationResponse) error {
	if versionResp == nil || ageRatingResp == nil {
		return nil
	}

	relationship := struct {
		Data asc.ResourceData `json:"data"`
	}{
		Data: asc.ResourceData{
			Type: asc.ResourceTypeAgeRatingDeclarations,
			ID:   ageRatingResp.Data.ID,
		},
	}

	relationships := map[string]json.RawMessage{}
	if len(versionResp.Data.Relationships) > 0 {
		if err := json.Unmarshal(versionResp.Data.Relationships, &relationships); err != nil {
			return fmt.Errorf("failed to parse app store version relationships: %w", err)
		}
	}

	if _, exists := relationships["ageRatingDeclaration"]; !exists {
		rawRelationship, err := json.Marshal(relationship)
		if err != nil {
			return fmt.Errorf("failed to encode age rating relationship: %w", err)
		}
		relationships["ageRatingDeclaration"] = rawRelationship
		rawRelationships, err := json.Marshal(relationships)
		if err != nil {
			return fmt.Errorf("failed to encode app store version relationships: %w", err)
		}
		versionResp.Data.Relationships = rawRelationships
	}

	included := make([]json.RawMessage, 0, 1)
	if len(versionResp.Included) > 0 {
		if err := json.Unmarshal(versionResp.Included, &included); err != nil {
			return fmt.Errorf("failed to parse included resources: %w", err)
		}
	}

	for _, item := range included {
		var resource asc.Resource[map[string]any]
		if err := json.Unmarshal(item, &resource); err != nil {
			return fmt.Errorf("failed to inspect included resource: %w", err)
		}
		if resource.Type == asc.ResourceTypeAgeRatingDeclarations && resource.ID == ageRatingResp.Data.ID {
			return nil
		}
	}

	rawAgeRating, err := json.Marshal(ageRatingResp.Data)
	if err != nil {
		return fmt.Errorf("failed to encode age rating include: %w", err)
	}
	included = append(included, rawAgeRating)

	rawIncluded, err := json.Marshal(included)
	if err != nil {
		return fmt.Errorf("failed to encode included resources: %w", err)
	}
	versionResp.Included = rawIncluded
	return nil
}
