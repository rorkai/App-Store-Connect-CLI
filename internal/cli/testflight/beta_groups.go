package testflight

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const buildGroupMembershipTimeout = 5 * time.Minute

// betaGroupSortValues lists the sort values GET /v1/betaGroups documents.
var betaGroupSortValues = []string{
	"name",
	"-name",
	"createdDate",
	"-createdDate",
	"publicLinkEnabled",
	"-publicLinkEnabled",
	"publicLinkLimit",
	"-publicLinkLimit",
}

var betaGroupIncludeValues = []string{
	"app",
	"builds",
	"betaTesters",
	"betaRecruitmentCriteria",
}

// These sparse-field values mirror the exact GET /v1/betaGroups OpenAPI
// enums. Keep relationship fields separate because Apple validates each
// resource type independently.
var betaGroupFieldsValues = []string{
	"name",
	"createdDate",
	"isInternalGroup",
	"hasAccessToAllBuilds",
	"publicLinkEnabled",
	"publicLinkId",
	"publicLinkLimitEnabled",
	"publicLinkLimit",
	"publicLink",
	"feedbackEnabled",
	"iosBuildsAvailableForAppleSiliconMac",
	"iosBuildsAvailableForAppleVision",
	"app",
	"builds",
	"betaTesters",
	"betaRecruitmentCriteria",
	"betaRecruitmentCriterionCompatibleBuildCheck",
}

var betaGroupBuildFieldsValues = []string{
	"version",
	"uploadedDate",
	"expirationDate",
	"expired",
	"minOsVersion",
	"lsMinimumSystemVersion",
	"computedMinMacOsVersion",
	"computedMinVisionOsVersion",
	"iconAssetToken",
	"processingState",
	"buildAudienceType",
	"usesNonExemptEncryption",
	"preReleaseVersion",
	"individualTesters",
	"betaGroups",
	"betaBuildLocalizations",
	"appEncryptionDeclaration",
	"betaAppReviewSubmission",
	"app",
	"buildBetaDetail",
	"appStoreVersion",
	"icons",
	"buildBundles",
	"buildUpload",
	"perfPowerMetrics",
	"diagnosticSignatures",
}

var betaGroupTesterFieldsValues = []string{
	"firstName",
	"lastName",
	"email",
	"inviteType",
	"state",
	"appDevices",
	"apps",
	"betaGroups",
	"builds",
}

var betaGroupRecruitmentCriteriaFieldsValues = []string{
	"lastModifiedDate",
	"deviceFamilyOsVersionFilters",
}

// Flag sets for `testflight groups list --build-id` conflicts. Help, validation,
// and tests share these slices so a newly rejected flag cannot land undocumented.
var (
	betaGroupsListMembershipPageControlFlags = []string{"global", "limit", "next"}
	betaGroupsListNameSortFlags              = []string{"name", "sort"}
	betaGroupsListQuerySurfaceFlags          = []string{
		"id",
		"public-link-enabled",
		"public-link-limit-enabled",
		"public-link",
		"fields",
		"app-fields",
		"build-fields",
		"tester-fields",
		"recruitment-criteria-fields",
		"include",
		"testers-limit",
		"builds-limit",
	}
	betaGroupsListBuildIDCompatibleFlags = []string{"app", "internal", "external", "paginate"}
)

func joinDashedFlagNames(names []string) string {
	if len(names) == 0 {
		return ""
	}
	flags := make([]string, len(names))
	for i, name := range names {
		flags[i] = "--" + name
	}
	switch len(flags) {
	case 1:
		return flags[0]
	case 2:
		return flags[0] + " and " + flags[1]
	default:
		return strings.Join(flags[:len(flags)-1], ", ") + ", and " + flags[len(flags)-1]
	}
}

// newBetaGroupsCommand returns the beta groups command with subcommands built on d.
func newBetaGroupsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "beta-groups",
		ShortUsage: "asc testflight beta-groups <subcommand> [flags]",
		ShortHelp:  "Manage TestFlight beta groups.",
		LongHelp: `Manage TestFlight beta groups.

Examples:
  asc testflight beta-groups list --app "APP_ID"
  asc testflight beta-groups list --build-id "BUILD_ID"
  asc testflight beta-groups list --app "APP_ID" --internal
  asc testflight beta-groups list --global --internal
  asc testflight beta-groups create --app "APP_ID" --name "Beta Testers"
  asc testflight beta-groups create --app "APP_ID" --name "Internal Testers" --internal
  asc testflight beta-groups app view --group-id "GROUP_ID"
  asc testflight beta-groups builds list --group-id "GROUP_ID"
  asc testflight beta-groups testers list --group-id "GROUP_ID"
  asc testflight beta-groups beta-recruitment-criteria view --group-id "GROUP_ID"
  asc testflight beta-groups beta-recruitment-criterion-compatible-build-check view --group-id "GROUP_ID"`,
	},
		newBetaGroupsListCommand(d),
		newBetaGroupsCreateCommand(d),
		newBetaGroupsGetCommand(d),
		newBetaGroupsAppCommand(d),
		newBetaGroupsRecruitmentCriteriaCommand(d),
		newBetaGroupsRecruitmentCriterionCompatibleBuildCheckCommand(d),
		newBetaGroupsUpdateCommand(d),
		newBetaGroupsAddTestersCommand(d),
		newBetaGroupsRemoveTestersCommand(d),
		newBetaGroupsBuildsCommand(d),
		newBetaGroupsTestersCommand(d),
		newBetaGroupsRelationshipsCommand(d),
		newBetaGroupsDeleteCommand(d),
	)
}

// newBetaGroupsListCommand returns the beta groups list subcommand built on d.
func newBetaGroupsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID or bundle ID (or ASC_APP_ID env)")
	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "List groups that contain this build ID")
	global := fs.Bool("global", false, "List beta groups across all apps (top-level endpoint)")
	internal := fs.Bool("internal", false, "Filter to internal groups only")
	external := fs.Bool("external", false, "Filter to external groups only")
	name := fs.String("name", "", "Filter to beta groups with this exact name")
	sort := fs.String("sort", "", "Sort order ("+strings.Join(betaGroupSortValues, ", ")+")")
	id := fs.String("id", "", "Filter by beta group ID(s), comma-separated")
	publicLinkEnabled := fs.String("public-link-enabled", "", "Filter by public link enabled state (true or false)")
	publicLinkLimitEnabled := fs.String("public-link-limit-enabled", "", "Filter by public link limit enabled state (true or false)")
	publicLink := fs.String("public-link", "", "Filter by public link value")
	fields := fs.String("fields", "", "Fields to include for beta groups, comma-separated")
	appFields := fs.String("app-fields", "", "Fields to include for related apps, comma-separated")
	buildFields := fs.String("build-fields", "", "Fields to include for related builds, comma-separated")
	testerFields := fs.String("tester-fields", "", "Fields to include for related beta testers, comma-separated")
	recruitmentCriteriaFields := fs.String("recruitment-criteria-fields", "", "Fields to include for related beta recruitment criteria, comma-separated")
	include := fs.String("include", "", "Include related resources: "+strings.Join(betaGroupIncludeValues, ", "))
	testersLimit := fs.Int("testers-limit", 0, "Maximum included beta testers (1-50)")
	buildsLimit := fs.Int("builds-limit", 0, "Maximum included builds (1-1000)")
	output := d.BindOutputFlags(fs)
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc testflight beta-groups list [flags]",
		ShortHelp:  "List TestFlight beta groups for an app or globally.",
		LongHelp: `List TestFlight beta groups for an app or globally.

The --build-id lookup resolves the build's app and
automatically paginates the app's groups, returning both explicit build
relationships and groups with all-build access.
App Store Connect exposes no GET /v1/builds/{id}/relationships/betaGroups. It
does document include=betaGroups on GET /v1/builds/{id}, but that read caps
included groups at limit[betaGroups]=50, has no documented build-side endpoint
for paging past the cap, and reports the same explicit linkage Apple can omit
for all-build groups. So the command prefers the documented betaGroups build
filter. If that filter is rejected, the command falls back to the inverse
group-to-build relationship.
All-build groups omitted by the filter are also checked through that inverse
linkage because Apple can omit their explicit relationships. These checks scan
linkage IDs only; cost scales with the checked groups and their build page count.
An Xcode Cloud build is listed only for the groups it was added to, because
groups with access to all builds do not get it automatically.

With --build-id, JSON output has groups, which says how each group gets the
build (membership), and data, which lists the same groups as betaGroups
resources with name, isInternalGroup, and hasAccessToAllBuilds.
A complete lookup with no memberships prints both arrays empty and exits 0.
If an inverse relationship or the origin of the build cannot be read, available matches and failures are
printed with complete=false and the command exits nonzero.

GET /v1/apps/{id}/betaGroups accepts only limit and fields[betaGroups], so
--fields alone stays on that app-scoped endpoint. --internal, --external,
--name, --sort, and the other query flags are served by GET /v1/betaGroups
with filter[app]. Those filters are applied by App Store Connect. For ordinary
one-page filtered and global listings, --limit is the page size. The stable
app-scoped --internal/--external aggregate fetches with the maximum page size
of 200 before applying --limit as the final cap. --name matches the exact group name,
also when that name contains a comma (with --app);
when an app-scoped name with spaces matches nothing, it is retried with the
app's spelling, such as the default group's non-breaking space.
The top-level endpoint also supports --id, --public-link-enabled,
--public-link-limit-enabled, and --public-link filters. Use --include with
--fields, --app-fields, --build-fields, --tester-fields, or
--recruitment-criteria-fields to shape related resources. --testers-limit and
--builds-limit cap included beta testers and builds respectively.
--build-id membership lookup is compatible only with --app, --internal, and --external
among query flags. It always reads every page, so --paginate is accepted.
Output flags still apply. It rejects page controls
(--global, --limit, --next), --name, --sort,
and query-surface flags (--id, --public-link-enabled, --public-link-limit-enabled,
--public-link, --fields, --app-fields, --build-fields, --tester-fields,
--recruitment-criteria-fields, --include, --testers-limit, and --builds-limit).

App-scoped --internal and --external continue to collect every matching page
automatically for compatibility when --name and --sort are absent. Combined
filters return one page unless --paginate is set. Global listings also keep
their standard one-page default.

Explicit --paginate uses a page size of 200 instead of --limit. For the stable
app-scoped --internal/--external behavior, --limit still caps the final
aggregate after every page is fetched.

A links.next URL already carries the query it came from, so --next cannot be
combined with query-shaping flags such as --internal, --external, --name,
--sort, --id, --public-link-enabled, --public-link-limit-enabled,
--public-link, --fields, --app-fields, --build-fields, --tester-fields,
--recruitment-criteria-fields, --include, --testers-limit, or --builds-limit.

Examples:
  asc testflight beta-groups list --app "APP_ID"
  asc testflight beta-groups list --build-id "BUILD_ID"
  asc testflight beta-groups list --build-id "BUILD_ID" --internal
  asc testflight beta-groups list --app "APP_ID" --internal
  asc testflight beta-groups list --app "APP_ID" --external
  asc testflight beta-groups list --app "APP_ID" --name "Beta Testers"
  asc testflight beta-groups list --app "APP_ID" --sort "-createdDate"
  asc testflight beta-groups list --global --public-link-enabled true
  asc testflight beta-groups list --global --include app,builds --builds-limit 100
  asc testflight beta-groups list --app "APP_ID" --limit 10
  asc testflight beta-groups list --app "APP_ID" --paginate
  asc testflight beta-groups list --global
  asc testflight beta-groups list --global --limit 50
  asc testflight beta-groups list --global --internal
  asc testflight beta-groups list --global --sort "name"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			// Both beta group reads follow a links.next URL verbatim, so any
			// query-shaping flag passed alongside --next would be dropped
			// without a trace. Reject the combination instead: the cursor URL
			// already carries the filters and sort of the query it came from.
			if err := d.ValidatePaginationFlags(
				ctx,
				fs,
				"testflight beta-groups list",
				200,
				"id",
				"public-link-enabled",
				"public-link-limit-enabled",
				"public-link",
				"fields",
				"app-fields",
				"build-fields",
				"tester-fields",
				"recruitment-criteria-fields",
				"include",
				"testers-limit",
				"builds-limit",
			); err != nil {
				return err
			}

			appIDSet := false
			buildIDSet := false
			nameSet := false
			sortSet := false
			idSet := false
			publicLinkEnabledSet := false
			publicLinkLimitEnabledSet := false
			publicLinkSet := false
			fieldsSet := false
			appFieldsSet := false
			buildFieldsSet := false
			testerFieldsSet := false
			recruitmentCriteriaFieldsSet := false
			includeSet := false
			testersLimitSet := false
			buildsLimitSet := false
			var buildConflicts []string
			fs.Visit(func(value *flag.Flag) {
				switch value.Name {
				case "app":
					appIDSet = true
				case "build-id":
					buildIDSet = true
				case "name":
					nameSet = true
				case "sort":
					sortSet = true
				case "id":
					idSet = true
				case "public-link-enabled":
					publicLinkEnabledSet = true
				case "public-link-limit-enabled":
					publicLinkLimitEnabledSet = true
				case "public-link":
					publicLinkSet = true
				case "fields":
					fieldsSet = true
				case "app-fields":
					appFieldsSet = true
				case "build-fields":
					buildFieldsSet = true
				case "tester-fields":
					testerFieldsSet = true
				case "recruitment-criteria-fields":
					recruitmentCriteriaFieldsSet = true
				case "include":
					includeSet = true
				case "testers-limit":
					testersLimitSet = true
				case "builds-limit":
					buildsLimitSet = true
				}
				if slices.Contains(betaGroupsListMembershipPageControlFlags, value.Name) ||
					slices.Contains(betaGroupsListNameSortFlags, value.Name) ||
					slices.Contains(betaGroupsListQuerySurfaceFlags, value.Name) {
					buildConflicts = append(buildConflicts, value.Name)
				}
			})

			appSelector := d.ResolveAppSelector(*appID)
			resolvedAppID := appSelector.Value
			if !buildIDSet && !*global && resolvedAppID == "" && strings.TrimSpace(*next) == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app or --global is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("")
			}

			command := shared.RewriteUsageMessage(ctx, "beta-groups list")
			sortValue := strings.TrimSpace(*sort)
			if sortSet && sortValue == "" {
				return d.InvalidUsageError(command + ": --sort cannot be empty")
			}
			if err := shared.ValidateSort(sortValue, betaGroupSortValues...); err != nil {
				return d.UsageErr(err)
			}
			nameValue := strings.TrimSpace(*name)
			if nameSet && nameValue == "" {
				return d.InvalidUsageError(command + ": --name cannot be empty")
			}

			if strings.TrimSpace(*next) != "" {
				for _, conflict := range []struct {
					set  bool
					name string
				}{
					{*internal, "--internal"},
					{*external, "--external"},
					{nameSet, "--name"},
					{sortSet, "--sort"},
				} {
					if conflict.set {
						return d.InvalidUsageError(shared.RewriteUsageMessage(ctx, "testflight beta-groups list") + ": --next cannot be combined with " + conflict.name)
					}
				}
			}

			publicLinkEnabledValue, err := parseBetaGroupsListBool("--public-link-enabled", *publicLinkEnabled, publicLinkEnabledSet)
			if err != nil {
				return d.UsageErr(err)
			}
			publicLinkLimitEnabledValue, err := parseBetaGroupsListBool("--public-link-limit-enabled", *publicLinkLimitEnabled, publicLinkLimitEnabledSet)
			if err != nil {
				return d.UsageErr(err)
			}

			idValues, err := parseBetaGroupsListCSV(command, "--id", *id, idSet)
			if err != nil {
				return d.UsageErr(err)
			}
			publicLinkValue := strings.TrimSpace(*publicLink)
			if publicLinkSet && publicLinkValue == "" {
				return d.InvalidUsageError(command + ": --public-link cannot be empty")
			}
			fieldsValue, err := parseBetaGroupsListFields(command, "--fields", *fields, fieldsSet, betaGroupFieldsValues)
			if err != nil {
				return d.UsageErr(err)
			}
			appFieldsValue, err := parseBetaGroupsListFields(command, "--app-fields", *appFields, appFieldsSet, shared.AppFieldsList())
			if err != nil {
				return d.UsageErr(err)
			}
			buildFieldsValue, err := parseBetaGroupsListFields(command, "--build-fields", *buildFields, buildFieldsSet, betaGroupBuildFieldsValues)
			if err != nil {
				return d.UsageErr(err)
			}
			testerFieldsValue, err := parseBetaGroupsListFields(command, "--tester-fields", *testerFields, testerFieldsSet, betaGroupTesterFieldsValues)
			if err != nil {
				return d.UsageErr(err)
			}
			recruitmentCriteriaFieldsValue, err := parseBetaGroupsListFields(command, "--recruitment-criteria-fields", *recruitmentCriteriaFields, recruitmentCriteriaFieldsSet, betaGroupRecruitmentCriteriaFieldsValues)
			if err != nil {
				return d.UsageErr(err)
			}
			includeValue, err := shared.NormalizeSelection(*include, betaGroupIncludeValues, "--include")
			if err != nil {
				return d.UsageErr(fmt.Errorf("%s: %w", command, err))
			}
			if includeSet && len(includeValue) == 0 {
				return d.InvalidUsageError(command + ": --include cannot be empty")
			}
			if (len(appFieldsValue) > 0 || appFieldsSet) && !slices.Contains(includeValue, "app") {
				return d.MissingUsageError(command + ": --app-fields requires --include app")
			}
			if (len(buildFieldsValue) > 0 || buildFieldsSet) && !slices.Contains(includeValue, "builds") {
				return d.MissingUsageError(command + ": --build-fields requires --include builds")
			}
			if (len(testerFieldsValue) > 0 || testerFieldsSet) && !slices.Contains(includeValue, "betaTesters") {
				return d.MissingUsageError(command + ": --tester-fields requires --include betaTesters")
			}
			if (len(recruitmentCriteriaFieldsValue) > 0 || recruitmentCriteriaFieldsSet) && !slices.Contains(includeValue, "betaRecruitmentCriteria") {
				return d.MissingUsageError(command + ": --recruitment-criteria-fields requires --include betaRecruitmentCriteria")
			}
			if testersLimitSet && (*testersLimit < 1 || *testersLimit > 50) {
				return d.InvalidUsageError(command + ": --testers-limit must be between 1 and 50")
			}
			if buildsLimitSet && (*buildsLimit < 1 || *buildsLimit > 1000) {
				return d.InvalidUsageError(command + ": --builds-limit must be between 1 and 1000")
			}
			if testersLimitSet && !slices.Contains(includeValue, "betaTesters") {
				return d.MissingUsageError(command + ": --testers-limit requires --include betaTesters")
			}
			if buildsLimitSet && !slices.Contains(includeValue, "builds") {
				return d.MissingUsageError(command + ": --builds-limit requires --include builds")
			}

			resolvedBuildID := strings.TrimSpace(*buildID)
			queryFilterSet := idSet || publicLinkEnabledSet || publicLinkLimitEnabledSet || publicLinkSet

			if *internal && *external {
				fmt.Fprintln(d.IO.ErrOut, "Error: --internal and --external are mutually exclusive")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--external")
			}
			if buildIDSet && resolvedBuildID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --build-id cannot be empty")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticInvalidInput, "--build-id")
			}
			if resolvedBuildID != "" && appIDSet && strings.TrimSpace(*appID) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app cannot be empty when used with --build-id")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticInvalidInput, "--app")
			}
			if resolvedBuildID != "" && shared.FlagProvided(fs, "paginate") && !*paginate {
				var message shared.JSONHint = "--paginate=false cannot be used with --build-id. Membership lookup always fetches every page; omit --paginate."
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.WithJSONRecoveryHint(shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--paginate"), message)
			}
			if resolvedBuildID != "" && len(buildConflicts) > 0 {
				message := joinDashedFlagNames(buildConflicts) + " cannot be used with --build-id. Membership lookup queries the build's app relationships directly and fetches all required pages."
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.WithJSONRecoveryHint(shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--"+buildConflicts[0]), shared.JSONHint(message))
			}

			if resolvedBuildID != "" {
				expectedAppID := ""
				if appIDSet {
					expectedAppID = strings.TrimSpace(*appID)
				}
				var internalFilter *bool
				if *internal {
					value := true
					internalFilter = &value
				} else if *external {
					value := false
					internalFilter = &value
				}

				return runBuildGroupMembershipList(
					ctx,
					d,
					resolvedBuildID,
					expectedAppID,
					internalFilter,
					*output.Output,
					*output.Pretty,
					"beta-groups list",
				)
			}

			// Reject --global + --app combination (check explicit flag, not resolved value)
			if *global && strings.TrimSpace(*appID) != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --global and --app are mutually exclusive")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("beta-groups list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			if strings.TrimSpace(*next) == "" && !*global {
				if nameValue == "" {
					appSelector = appSelector.ForRead(idValues...)
				}
				resolvedAppID, err = shared.ResolveAppBundleIDSelector(requestCtx, client, appSelector.Value)
				if err != nil {
					return fmt.Errorf("beta-groups list: %w", err)
				}
			}

			var internalFilter *bool
			if *internal {
				v := true
				internalFilter = &v
			} else if *external {
				v := false
				internalFilter = &v
			}

			opts := []asc.BetaGroupsOption{
				asc.Limit[asc.BetaGroupsOption](*limit),
				asc.NextURL[asc.BetaGroupsOption](*next),
			}
			if internalFilter != nil {
				opts = append(opts, asc.WithBetaGroupsIsInternal(*internalFilter))
			}
			// Apple reads a comma in filter[name] as OR, so a group whose own
			// name has one is selected by ID.
			filterIDs, nameFilter := idValues, nameValue
			if strings.Contains(nameValue, ",") && !*global {
				named, err := appBetaGroupsNamed(requestCtx, client, resolvedAppID, nameValue)
				if err != nil {
					return fmt.Errorf("beta-groups list: %w", err)
				}
				var namedIDs []string
				for _, group := range preferExactBetaGroupName(named, nameValue) {
					if len(idValues) == 0 || slices.Contains(idValues, group.ID) {
						namedIDs = append(namedIDs, group.ID)
					}
				}
				if len(named) > 0 && len(namedIDs) == 0 {
					return d.PrintOutput(&asc.BetaGroupsResponse{Data: []asc.Resource[asc.BetaGroupAttributes]{}}, *output.Output, *output.Pretty)
				}
				if len(namedIDs) > 0 {
					filterIDs, nameFilter = namedIDs, ""
				}
			}
			if nameFilter != "" {
				opts = append(opts, asc.WithBetaGroupsName(nameFilter))
			}
			if sortValue != "" {
				opts = append(opts, asc.WithBetaGroupsSort(sortValue))
			}
			if publicLinkEnabledValue != nil {
				opts = append(opts, asc.WithBetaGroupsPublicLinkEnabled(*publicLinkEnabledValue))
			}
			if publicLinkLimitEnabledValue != nil {
				opts = append(opts, asc.WithBetaGroupsPublicLinkLimitEnabled(*publicLinkLimitEnabledValue))
			}
			if len(filterIDs) > 0 {
				opts = append(opts, asc.WithBetaGroupsIDs(filterIDs))
			}
			if publicLinkValue != "" {
				opts = append(opts, asc.WithBetaGroupsPublicLink(publicLinkValue))
			}
			opts = append(
				opts,
				asc.WithBetaGroupsFields(fieldsValue),
				asc.WithBetaGroupsAppFields(appFieldsValue),
				asc.WithBetaGroupsBuildFields(buildFieldsValue),
				asc.WithBetaGroupsBetaTesterFields(testerFieldsValue),
				asc.WithBetaGroupsBetaRecruitmentCriteriaFields(recruitmentCriteriaFieldsValue),
				asc.WithBetaGroupsInclude(includeValue),
				asc.WithBetaGroupsBetaTestersLimit(*testersLimit),
				asc.WithBetaGroupsBuildsLimit(*buildsLimit),
			)

			// GET /v1/apps/{id}/betaGroups accepts only limit and
			// fields[betaGroups]. GET /v1/betaGroups accepts filter[app]
			// alongside filter[isInternalGroup], filter[name], and sort, so any
			// request that needs one of those is routed there instead of being
			// narrowed client-side after walking every page.
			useTopLevelEndpoint := *global || internalFilter != nil || nameValue != "" || sortValue != "" ||
				len(idValues) > 0 || publicLinkEnabledValue != nil || publicLinkLimitEnabledValue != nil || publicLinkValue != "" ||
				len(appFieldsValue) > 0 || len(buildFieldsValue) > 0 || len(testerFieldsValue) > 0 ||
				len(recruitmentCriteriaFieldsValue) > 0 || len(includeValue) > 0 || *testersLimit > 0 || *buildsLimit > 0
			if useTopLevelEndpoint && !*global && resolvedAppID != "" {
				opts = append(opts, asc.WithBetaGroupsApps([]string{resolvedAppID}))
			}

			listPage := func(ctx context.Context, pageOpts ...asc.BetaGroupsOption) (asc.PaginatedResponse, error) {
				if useTopLevelEndpoint {
					return client.ListBetaGroups(ctx, pageOpts...)
				}
				return client.GetBetaGroups(ctx, resolvedAppID, pageOpts...)
			}
			// Apple's filter[name] matches exact spellings, but each app's default
			// group name has a non-breaking space that users cannot type. When an
			// app-scoped name with spaces finds nothing, retry with Apple's spelling.
			firstPage := func(ctx context.Context, pageOpts ...asc.BetaGroupsOption) (asc.PaginatedResponse, error) {
				page, err := listPage(ctx, pageOpts...)
				if err != nil || *global || !strings.ContainsFunc(nameFilter, unicode.IsSpace) || len(page.(*asc.BetaGroupsResponse).Data) > 0 {
					return page, err
				}
				named, err := appBetaGroupsNamed(ctx, client, resolvedAppID, nameValue)
				if err != nil || len(named) == 0 {
					return page, err
				}
				var spellings []string
				for _, group := range named {
					if !slices.Contains(spellings, group.Attributes.Name) {
						spellings = append(spellings, group.Attributes.Name)
					}
				}
				return listPage(ctx, append(slices.Clone(pageOpts), asc.WithBetaGroupsName(strings.Join(spellings, ",")))...)
			}

			// App-scoped internal/external filtering historically returned every
			// matching page without requiring --paginate. Keep that stable behavior
			// while moving the filtering itself to the top-level endpoint. The new
			// name/sort flags retain the normal one-page default.
			stableAppScopedFilter := !*global && resolvedAppID != "" && internalFilter != nil && nameValue == "" && sortValue == "" && !queryFilterSet
			if stableAppScopedFilter && !*paginate {
				// Fetch with Apple's maximum page size before applying the
				// stable client-side cap. Passing a small --limit here would
				// make a large filtered set require one request per page.
				firstPageOpts := append(slices.Clone(opts), asc.Limit[asc.BetaGroupsOption](200))
				firstPage, err := listPage(requestCtx, firstPageOpts...)
				if err != nil {
					return fmt.Errorf("beta-groups list: failed to fetch: %w", err)
				}
				groups, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return listPage(ctx, asc.NextURL[asc.BetaGroupsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("beta-groups list: %w", err)
				}
				if err := preserveFilteredBetaGroupsLimit(d, groups, *limit); err != nil {
					return fmt.Errorf("beta-groups list: %w", err)
				}

				return d.PrintOutput(groups, *output.Output, *output.Pretty)
			}

			if *paginate {
				paginateOpts := append(slices.Clone(opts), asc.Limit[asc.BetaGroupsOption](200))
				groups, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						return firstPage(ctx, paginateOpts...)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return listPage(ctx, asc.NextURL[asc.BetaGroupsOption](nextURL))
					},
				)
				if err != nil {
					return fmt.Errorf("beta-groups list: %w", err)
				}
				if stableAppScopedFilter {
					if err := preserveFilteredBetaGroupsLimit(d, groups, *limit); err != nil {
						return fmt.Errorf("beta-groups list: %w", err)
					}
				}

				return d.PrintOutput(groups, *output.Output, *output.Pretty)
			}

			groups, err := firstPage(requestCtx, opts...)
			if err != nil {
				return fmt.Errorf("beta-groups list: failed to fetch: %w", err)
			}

			return d.PrintOutput(groups, *output.Output, *output.Pretty)
		},
	}
}

// appBetaGroupsNamed returns the app's groups whose name equals name after
// shared.NormalizeBetaGroupName. It reads the app's whole group list because
// Apple's filter[name] matches exact spellings and reads a comma as OR.
func appBetaGroupsNamed(ctx context.Context, client *asc.Client, appID, name string) ([]asc.Resource[asc.BetaGroupAttributes], error) {
	firstPage, err := client.GetBetaGroups(ctx, appID, asc.Limit[asc.BetaGroupsOption](200), asc.WithBetaGroupsFields([]string{"name"}))
	if err != nil {
		return nil, err
	}
	all, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetBetaGroups(ctx, appID, asc.NextURL[asc.BetaGroupsOption](nextURL))
	})
	if err != nil {
		return nil, err
	}
	want := strings.ToLower(shared.NormalizeBetaGroupName(name))
	var matches []asc.Resource[asc.BetaGroupAttributes]
	for _, group := range all.(*asc.BetaGroupsResponse).Data {
		if strings.ToLower(shared.NormalizeBetaGroupName(group.Attributes.Name)) == want {
			matches = append(matches, group)
		}
	}
	return matches, nil
}

// preferExactBetaGroupName keeps the groups named exactly name when there are any.
func preferExactBetaGroupName(groups []asc.Resource[asc.BetaGroupAttributes], name string) []asc.Resource[asc.BetaGroupAttributes] {
	var exact []asc.Resource[asc.BetaGroupAttributes]
	for _, group := range groups {
		if group.Attributes.Name == name {
			exact = append(exact, group)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return groups
}

func preserveFilteredBetaGroupsLimit(d *shared.Deps, groups asc.PaginatedResponse, limit int) error {
	if limit <= 0 {
		return nil
	}

	response, ok := groups.(*asc.BetaGroupsResponse)
	if !ok {
		return fmt.Errorf("unexpected response type %T", groups)
	}
	if len(response.Data) <= limit {
		return nil
	}

	total := len(response.Data)
	response.Data = response.Data[:limit]
	fmt.Fprintf(d.IO.ErrOut, "Warning: showing %d of %d filtered groups (--limit %d); rerun without --limit for all\n", limit, total, limit)
	return nil
}

func parseBetaGroupsListBool(flagName, value string, set bool) (*bool, error) {
	if !set {
		return nil, nil
	}
	parsed, err := shared.ParseOptionalBoolFlag(flagName, value)
	if err != nil {
		return nil, err
	}
	if parsed == nil {
		return nil, fmt.Errorf("%s must be true or false", flagName)
	}
	return parsed, nil
}

func parseBetaGroupsListCSV(command, flagName, value string, set bool) ([]string, error) {
	values := shared.SplitCSV(value)
	if set && len(values) == 0 {
		return nil, fmt.Errorf("%s: %s cannot be empty", command, flagName)
	}
	return values, nil
}

func parseBetaGroupsListFields(command, flagName, value string, set bool, allowed []string) ([]string, error) {
	values, err := shared.NormalizeSelection(value, allowed, flagName)
	if err != nil {
		return nil, err
	}
	if set && len(values) == 0 {
		return nil, fmt.Errorf("%s: %s cannot be empty", command, flagName)
	}
	return values, nil
}

// BuildGroupsListCommandConfig configures the build-centric beta-group lookup
// surface while keeping the membership implementation in one place.
type BuildGroupsListCommandConfig struct {
	ShortUsage  string
	ShortHelp   string
	LongHelp    string
	ErrorPrefix string
}

// BuildGroupsListCommandWith returns a narrow list command for beta groups
// that contain a required build ID, built on d.
func BuildGroupsListCommandWith(d *shared.Deps, config BuildGroupsListCommandConfig) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID whose TestFlight groups should be listed")
	shared.BindFlagAlias(fs, "build", "build-id")
	shared.BindFlagAlias(fs, "id", "build-id")
	output := d.BindOutputFlags(fs)

	errorPrefix := strings.TrimSpace(config.ErrorPrefix)
	if errorPrefix == "" {
		errorPrefix = "builds groups list"
	}

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: config.ShortUsage,
		ShortHelp:  config.ShortHelp,
		LongHelp:   config.LongHelp,
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedBuildID := strings.TrimSpace(*buildID)
			buildIDSet := shared.FlagProvided(fs, "build-id")
			if buildIDSet && resolvedBuildID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --build-id cannot be empty")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticInvalidInput, "--build-id")
			}
			if resolvedBuildID == "" {
				return d.RequiredFlag("--build-id")
			}

			return runBuildGroupMembershipList(
				ctx,
				d,
				resolvedBuildID,
				"",
				nil,
				*output.Output,
				*output.Pretty,
				errorPrefix,
			)
		},
	}
}

func runBuildGroupMembershipList(
	ctx context.Context,
	d *shared.Deps,
	buildID string,
	expectedAppID string,
	internalFilter *bool,
	output string,
	pretty bool,
	errorPrefix string,
) error {
	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("%s: %w", errorPrefix, err)
	}

	requestCtx, cancel := contextWithBuildGroupMembershipTimeout(ctx, d)
	defer cancel()

	result, usedFallback, lookupErr := lookupBuildGroupMembership(
		requestCtx,
		client,
		buildID,
		expectedAppID,
		internalFilter,
	)
	if usedFallback {
		fmt.Fprintln(d.IO.ErrOut, "Apple rejected the documented betaGroups build filter; falling back to inverse group build relationships (cost scales with groups and build pages)")
	}
	if result == nil {
		return fmt.Errorf("%s: %w", errorPrefix, lookupErr)
	}
	if err := d.PrintOutput(result, output, pretty); err != nil {
		return err
	}
	if lookupErr != nil {
		fmt.Fprintf(d.IO.ErrOut, "%d group membership lookup failed; membership result is incomplete\n", len(result.Failures))
		return shared.NewReportedError(lookupErr)
	}
	return nil
}

func contextWithBuildGroupMembershipTimeout(ctx context.Context, d *shared.Deps) (context.Context, context.CancelFunc) {
	return d.ResolvedTimeout(ctx, buildGroupMembershipTimeout)
}

// newBetaGroupsCreateCommand returns the beta groups create subcommand built on d.
func newBetaGroupsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID or bundle ID (or ASC_APP_ID env)")
	name := fs.String("name", "", "Beta group name")
	var internal shared.OptionalBool
	internal.EnableBoolFlag()
	fs.Var(&internal, "internal", "Create as internal group")
	var accessAllBuilds shared.OptionalBool
	accessAllBuilds.EnableBoolFlag()
	fs.Var(&accessAllBuilds, "access-all-builds", "Give the group access to all builds")
	var publicLinkEnabled shared.OptionalBool
	publicLinkEnabled.EnableBoolFlag()
	fs.Var(&publicLinkEnabled, "public-link-enabled", "Enable the public link")
	var publicLinkLimitEnabled shared.OptionalBool
	publicLinkLimitEnabled.EnableBoolFlag()
	fs.Var(&publicLinkLimitEnabled, "public-link-limit-enabled", "Enable the public link tester limit")
	publicLinkLimit := fs.Int("public-link-limit", 0, "Public link tester limit (1-10000)")
	var feedbackEnabled shared.OptionalBool
	feedbackEnabled.EnableBoolFlag()
	fs.Var(&feedbackEnabled, "feedback-enabled", "Enable tester feedback")
	buildID := shared.BindOnceCSVFlag(fs, "build-id", "Build ID(s) to attach, comma-separated")
	tester := shared.BindOnceCSVFlag(fs, "tester", "Beta tester ID(s) to attach, comma-separated")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc testflight beta-groups create [flags]",
		ShortHelp:  "Create a TestFlight beta group.",
		LongHelp: `Create a TestFlight beta group.

--build-id and --tester attach existing builds and beta testers in the create
request itself. App Store Connect can create the group even when that request
fails, for example on an unknown build ID. The error then names the group it
found and the commands to attach the builds and testers or delete it, so a
retry does not make a duplicate group.

Examples:
  asc testflight beta-groups create --app "APP_ID" --name "Beta Testers"
  asc testflight beta-groups create --app "APP_ID" --name "Beta Testers" --build-id "BUILD_ID1,BUILD_ID2" --tester "TESTER_ID1,TESTER_ID2"
  asc testflight beta-groups create --app "APP_ID" --name "Internal Testers" --internal --access-all-builds
  asc testflight beta-groups create --app "APP_ID" --name "Public Beta" --public-link-enabled --public-link-limit-enabled --public-link-limit 250 --feedback-enabled`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}
			if strings.TrimSpace(*name) == "" {
				return d.RequiredFlag("--name")
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})
			if internal.Value() && (publicLinkEnabled.IsSet() || publicLinkLimitEnabled.IsSet() || visited["public-link-limit"]) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --internal cannot be combined with public link controls")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--internal")
			}
			if visited["public-link-limit"] && (*publicLinkLimit < 1 || *publicLinkLimit > 10000) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --public-link-limit must be between 1 and 10000")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticInvalidInput, "--public-link-limit")
			}
			if publicLinkLimitEnabled.IsSet() && publicLinkLimitEnabled.Value() && !visited["public-link-limit"] {
				fmt.Fprintln(d.IO.ErrOut, "Error: --public-link-limit is required when enabling public link limit")
				return shared.MissingRequiredUsageError("--public-link-limit")
			}
			buildIDs, err := parseCreateRelationshipIDs(d, buildID, "--build-id")
			if err != nil {
				return err
			}
			testerIDs, err := parseCreateRelationshipIDs(d, tester, "--tester")
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("beta-groups create: %w", err)
			}
			resolvedAppID, err = lookupAppID(ctx, d, client, resolvedAppID)
			if err != nil {
				return fmt.Errorf("beta-groups create: %w", err)
			}

			var publicLinkLimitAttr *int
			if visited["public-link-limit"] {
				publicLinkLimitAttr = publicLinkLimit
			}
			attrs := asc.BetaGroupCreateAttributes{
				Name:                   strings.TrimSpace(*name),
				IsInternalGroup:        optionalBetaGroupCreateBool(internal),
				HasAccessToAllBuilds:   optionalBetaGroupCreateBool(accessAllBuilds),
				PublicLinkEnabled:      optionalBetaGroupCreateBool(publicLinkEnabled),
				PublicLinkLimitEnabled: optionalBetaGroupCreateBool(publicLinkLimitEnabled),
				PublicLinkLimit:        publicLinkLimitAttr,
				FeedbackEnabled:        optionalBetaGroupCreateBool(feedbackEnabled),
			}

			hasRelationships := len(buildIDs) > 0 || len(testerIDs) > 0
			var existingIDs map[string]bool
			if hasRelationships {
				existingIDs = listBetaGroupIDsByName(ctx, d, client, resolvedAppID, attrs.Name)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			group, err := client.CreateBetaGroupWithAttributes(requestCtx, resolvedAppID, attrs, buildIDs, testerIDs)
			if err != nil {
				err = fmt.Errorf("beta-groups create: failed to create: %w", err)
				if !hasRelationships {
					return explainNewAppBetaGroupRefusal(err)
				}
				if errors.Is(err, asc.ErrUnauthorized) || errors.Is(err, asc.ErrForbidden) {
					return err
				}
				if existingIDs == nil {
					return maybeCreatedBetaGroupError(err, resolvedAppID, attrs.Name)
				}
				apiErr, ok := errors.AsType[*asc.APIError](err)
				getsAllBuilds := ok && apiErr.StatusCode == http.StatusUnprocessableEntity &&
					len(buildIDs) > 0 && internal.Value() && accessAllBuilds.Value()
				return explainPartialBetaGroupCreate(ctx, d, client, resolvedAppID, attrs.Name, getsAllBuilds, existingIDs, buildIDs, testerIDs, err)
			}

			if err := d.PrintOutput(group, *output.Output, *output.Pretty); err != nil {
				return err
			}
			if accessAllBuilds.Value() && !internal.Value() && !group.Data.Attributes.HasAccessToAllBuilds {
				fmt.Fprintf(d.IO.ErrOut, "Warning: --access-all-builds had no effect on group %q: only internal groups can get every build. Add builds with asc builds add-groups --build-id BUILD_ID --group %q\n",
					group.Data.ID, group.Data.ID)
			}
			return nil
		},
	}
}

const (
	partialBetaGroupCreateJSONHint   = "App Store Connect created the group despite the failure. Find it with asc testflight groups list --app APP_ID --name NAME --paginate; an older group can have the same name. Check its builds and testers, then add the missing ones, or delete it before retrying."
	allBuildsBetaGroupCreateJSONHint = "App Store Connect created the group, or may have, despite the failure. Such a group gets every build except Xcode Cloud builds, so for an uploaded build nothing is left to do. Do not create the group again before you find it with asc testflight groups list --app APP_ID --name NAME --paginate. Add an Xcode Cloud build with asc builds add-groups --build-id BUILD_ID --group GROUP_ID, and check its testers."
	maybeCreatedBetaGroupJSONHint    = "App Store Connect may have created the group despite the failure. Check with asc testflight groups list --app APP_ID --name NAME --paginate before retrying; an older group can have the same name."
)

// explainNewAppBetaGroupRefusal explains a create without builds or testers
// that Apple refused for a relationship: the app is the only one it had.
func explainNewAppBetaGroupRefusal(err error) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict || !slices.Contains(apiErr.AllCodes, "ENTITY_ERROR.RELATIONSHIP.INVALID") {
		return err
	}
	const hint shared.JSONHint = "App Store Connect did not accept the app for a TestFlight group. If the app was just created, TestFlight may still be getting it ready: wait about 30 seconds and run the same command again."
	return shared.WithRecoveryHints(err, string(hint), hint)
}

// explainPartialBetaGroupCreate adds what a failed create left behind. Live App
// Store Connect returned 404 for a missing build ID yet still created the
// group, so a blind retry would make a duplicate. Only groups missing from
// existingIDs, listed before the create, count as made by this command. Apple
// refuses a build for an internal group that gets all builds, except an Xcode
// Cloud build, so getsAllBuilds does not ask for the build to be added.
func explainPartialBetaGroupCreate(ctx context.Context, d *shared.Deps, client *asc.Client, appID, name string, getsAllBuilds bool, existingIDs map[string]bool, buildIDs, testerIDs []string, createErr error) error {
	lookupCtx, cancel := d.Timeout(ctx)
	defer cancel()

	groups, err := listAllBetaGroupsByName(lookupCtx, client, appID, name)
	if err != nil {
		return maybeCreatedBetaGroupError(createErr, appID, name)
	}

	var ids []string
	for _, group := range groups {
		if !existingIDs[group.ID] {
			ids = append(ids, group.ID)
		}
	}
	if len(ids) == 0 {
		return createErr
	}
	groupID := "GROUP_ID"
	var jsonHint shared.JSONHint = maybeCreatedBetaGroupJSONHint
	var b strings.Builder
	if len(ids) == 1 {
		groupID = ids[0]
		jsonHint = partialBetaGroupCreateJSONHint
		fmt.Fprintf(&b, "App Store Connect created group %q despite the failure, without its builds or testers.", groupID)
	} else {
		fmt.Fprintf(&b, "App Store Connect may have created one of the groups named %q despite the failure: %s.", name, strings.Join(ids, ", "))
	}
	if getsAllBuilds {
		jsonHint = allBuildsBetaGroupCreateJSONHint
		b.WriteString(" The group gets every build except Xcode Cloud builds, so for an uploaded build nothing is left to do. Do not create the group again. Add an Xcode Cloud build")
		if len(testerIDs) > 0 {
			b.WriteString(" or the testers")
		}
		b.WriteString(" with:")
	} else {
		b.WriteString(" Attach them after fixing the IDs, or delete the group before retrying:")
	}
	for _, buildID := range buildIDs {
		fmt.Fprintf(&b, "\n  asc builds add-groups --build-id %q --group %q", buildID, groupID)
	}
	if len(testerIDs) > 0 {
		fmt.Fprintf(&b, "\n  asc testflight groups add-testers --group %q --tester %q", groupID, strings.Join(testerIDs, ","))
	}
	if !getsAllBuilds {
		fmt.Fprintf(&b, "\n  asc testflight groups delete --id %q --confirm", groupID)
	}
	return shared.WithJSONRecoveryHint(fmt.Errorf("%w\n%s", createErr, b.String()), jsonHint)
}

func maybeCreatedBetaGroupError(createErr error, appID, name string) error {
	return shared.WithJSONRecoveryHint(
		fmt.Errorf("%w\nApp Store Connect may have created the group anyway. Check with `asc testflight groups list --app %q --name %s` before retrying", createErr, appID, shared.ShellQuoteFlagValueOr(name, "GROUP_NAME")),
		maybeCreatedBetaGroupJSONHint,
	)
}

// listBetaGroupIDsByName returns nil when the lookup fails, so a failed create
// claims nothing about which group it left behind.
func listBetaGroupIDsByName(ctx context.Context, d *shared.Deps, client *asc.Client, appID, name string) map[string]bool {
	lookupCtx, cancel := d.Timeout(ctx)
	defer cancel()

	groups, err := listAllBetaGroupsByName(lookupCtx, client, appID, name)
	if err != nil {
		return nil
	}
	ids := make(map[string]bool, len(groups))
	for _, group := range groups {
		ids[group.ID] = true
	}
	return ids
}

// listAllBetaGroupsByName follows every page, so the before and after lists
// compare whole sets.
func listAllBetaGroupsByName(ctx context.Context, client *asc.Client, appID, name string) ([]asc.Resource[asc.BetaGroupAttributes], error) {
	if strings.Contains(name, ",") {
		groups, err := appBetaGroupsNamed(ctx, client, appID, name)
		return preferExactBetaGroupName(groups, name), err
	}
	firstPage, err := client.ListBetaGroups(ctx, asc.WithBetaGroupsApps([]string{appID}), asc.WithBetaGroupsName(name), asc.Limit[asc.BetaGroupsOption](200))
	if err != nil {
		return nil, err
	}
	all, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.ListBetaGroups(ctx, asc.NextURL[asc.BetaGroupsOption](nextURL))
	})
	if err != nil {
		return nil, err
	}
	groups, ok := all.(*asc.BetaGroupsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected beta groups response %T", all)
	}
	return groups.Data, nil
}

func optionalBetaGroupCreateBool(value shared.OptionalBool) *bool {
	if !value.IsSet() {
		return nil
	}
	result := value.Value()
	return &result
}

// newBetaGroupsGetCommand returns the beta groups get subcommand built on d.
func newBetaGroupsGetCommand(d *shared.Deps) *ffcli.Command {
	var include []string
	command := shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc testflight beta-groups view [flags]",
		ShortHelp:  "View a TestFlight beta group by ID.",
		LongHelp: `View a TestFlight beta group by ID.

--include adds the related resources to the response's "included" array. Apple
may include only some of the testers and builds. For all of them, run
asc testflight groups testers list or asc testflight groups builds list with
--group-id and --paginate.

Examples:
  asc testflight beta-groups view --id "GROUP_ID"
  asc testflight beta-groups view --id "GROUP_ID" --include app,betaRecruitmentCriteria --output json`,
		IDUsage:     "Beta group ID",
		IDType:      "betaGroups",
		ErrorPrefix: "beta-groups view",
		Flags:       shared.IncludeFlag(d, &include, betaGroupIncludeValues...),
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetBetaGroup(ctx, id, asc.WithBetaGroupInclude(include))
		},
	})
	shared.BindFlagAlias(command.FlagSet, "group-id", "id")
	return command
}

// newBetaGroupsUpdateCommand returns the beta groups update subcommand built on d.
func newBetaGroupsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("update", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "betaGroups", "Beta group ID")
	name := fs.String("name", "", "Beta group name")
	publicLinkEnabled := fs.Bool("public-link-enabled", false, "Enable public link")
	publicLinkLimitEnabled := fs.Bool("public-link-limit-enabled", false, "Enable public link limit")
	publicLinkLimit := fs.Int("public-link-limit", 0, "Public link limit (1-10000)")
	feedbackEnabled := fs.Bool("feedback-enabled", false, "Enable feedback")
	var iosBuildsAvailableForAppleSiliconMac shared.OptionalBool
	iosBuildsAvailableForAppleSiliconMac.EnableBoolFlag()
	fs.Var(&iosBuildsAvailableForAppleSiliconMac, "ios-builds-available-for-apple-silicon-mac", "Make the group's iOS builds available on Apple silicon Macs")
	var iosBuildsAvailableForAppleVision shared.OptionalBool
	iosBuildsAvailableForAppleVision.EnableBoolFlag()
	fs.Var(&iosBuildsAvailableForAppleVision, "ios-builds-available-for-apple-vision", "Make the group's iOS builds available on Apple Vision")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc testflight beta-groups update [flags]",
		ShortHelp:  "Update a TestFlight beta group.",
		LongHelp: `Update a TestFlight beta group.

Examples:
  asc testflight beta-groups update --id "GROUP_ID" --name "New Name"
  asc testflight beta-groups update --id "GROUP_ID" --public-link-enabled --public-link-limit 100
  asc testflight beta-groups update --id "GROUP_ID" --feedback-enabled
  asc testflight beta-groups update --id "GROUP_ID" --ios-builds-available-for-apple-silicon-mac --ios-builds-available-for-apple-vision=false`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedID := strings.TrimSpace(*id)
			if trimmedID == "" {
				return d.RequiredFlag("--id")
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})

			if visited["public-link-limit"] && (*publicLinkLimit < 1 || *publicLinkLimit > 10000) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --public-link-limit must be between 1 and 10000")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticInvalidInput, "--public-link-limit")
			}

			hasUpdates := strings.TrimSpace(*name) != "" ||
				visited["public-link-enabled"] ||
				visited["public-link-limit-enabled"] ||
				visited["public-link-limit"] ||
				visited["feedback-enabled"] ||
				iosBuildsAvailableForAppleSiliconMac.IsSet() ||
				iosBuildsAvailableForAppleVision.IsSet()
			if !hasUpdates {
				return d.UpdateFlagRequired(fs, name, publicLinkEnabled, publicLinkLimitEnabled, publicLinkLimit, feedbackEnabled, &iosBuildsAvailableForAppleSiliconMac, &iosBuildsAvailableForAppleVision)
			}

			if visited["public-link-limit-enabled"] && *publicLinkLimitEnabled && !visited["public-link-limit"] {
				fmt.Fprintln(d.IO.ErrOut, "Error: --public-link-limit is required when enabling public link limit")
				return shared.MissingRequiredUsageError("--public-link-limit")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("beta-groups update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			var publicLinkEnabledAttr *bool
			var publicLinkLimitEnabledAttr *bool
			var feedbackEnabledAttr *bool

			if visited["public-link-enabled"] {
				publicLinkEnabledAttr = publicLinkEnabled
			}
			if visited["public-link-limit-enabled"] {
				publicLinkLimitEnabledAttr = publicLinkLimitEnabled
			}
			if visited["feedback-enabled"] {
				feedbackEnabledAttr = feedbackEnabled
			}

			req := asc.BetaGroupUpdateRequest{
				Data: asc.BetaGroupUpdateData{
					Type: asc.ResourceTypeBetaGroups,
					ID:   trimmedID,
					Attributes: &asc.BetaGroupUpdateAttributes{
						Name:                                 strings.TrimSpace(*name),
						PublicLinkEnabled:                    publicLinkEnabledAttr,
						PublicLinkLimitEnabled:               publicLinkLimitEnabledAttr,
						PublicLinkLimit:                      *publicLinkLimit,
						FeedbackEnabled:                      feedbackEnabledAttr,
						IOSBuildsAvailableForAppleSiliconMac: optionalBetaGroupCreateBool(iosBuildsAvailableForAppleSiliconMac),
						IOSBuildsAvailableForAppleVision:     optionalBetaGroupCreateBool(iosBuildsAvailableForAppleVision),
					},
				},
			}

			group, err := client.UpdateBetaGroup(requestCtx, trimmedID, req)
			if err != nil {
				return fmt.Errorf("beta-groups update: failed to update: %w", err)
			}

			return d.PrintOutput(group, *output.Output, *output.Pretty)
		},
	}
}

// newBetaGroupsDeleteCommand returns the beta groups delete subcommand built on d.
func newBetaGroupsDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("delete", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "betaGroups", "Beta group ID")
	confirm := fs.Bool("confirm", false, "Confirm deletion")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc testflight beta-groups delete --id \"GROUP_ID\" --confirm",
		ShortHelp:  "Delete a TestFlight beta group.",
		LongHelp: `Delete a TestFlight beta group.

Examples:
  asc testflight beta-groups delete --id "GROUP_ID" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*id) == "" {
				return d.RequiredFlag("--id")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("beta-groups delete: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if err := client.DeleteBetaGroup(requestCtx, strings.TrimSpace(*id)); err != nil {
				return fmt.Errorf("beta-groups delete: failed to delete: %w", err)
			}

			result := &asc.DeleteResult{ID: strings.TrimSpace(*id), Deleted: true}
			if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
				return err
			}

			fmt.Fprintf(d.IO.ErrOut, "Successfully deleted group %s\n", strings.TrimSpace(*id))
			return nil
		},
	}
}

// newBetaGroupsAddTestersCommand returns the beta groups add-testers subcommand built on d.
func newBetaGroupsAddTestersCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("add-testers", flag.ExitOnError)

	group := shared.BindResourceIDFlag(fs, "group", "betaGroups", "Beta group ID")
	shared.BindFlagAlias(fs, "group-id", "group")
	tester := shared.BindOnceCSVFlag(fs, "tester", "Beta tester ID(s), comma-separated")
	email := shared.BindOnceCSVFlag(fs, "email", "Beta tester email(s), comma-separated")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "add-testers",
		ShortUsage: "asc testflight beta-groups add-testers --group \"GROUP_ID\" [--tester \"TESTER_ID[,TESTER_ID...]\" | --email \"EMAIL[,EMAIL...]\"]",
		ShortHelp:  "Add beta testers to a beta group.",
		LongHelp: `Add beta testers to a beta group.

Adding a tester who is already in the group is an expected negative: App Store
Connect rejects the request with HTTP 409, and asc reports the membership that
already holds as a skip receipt ("action":"skipped") and exits 0. The conflict
is only forgiven when a read-back confirms every requested tester is in the
group; every other conflict still fails.

--email only resolves people who are already testers of the group's app;
invite new people with: asc testflight testers add --app "APP_ID" --email "EMAIL" --group "GROUP_ID"

Examples:
  asc testflight beta-groups add-testers --group "GROUP_ID" --tester "TESTER_ID"
  asc testflight beta-groups add-testers --group "GROUP_ID" --tester "TESTER_ID1,TESTER_ID2"
  asc testflight beta-groups add-testers --group "GROUP_ID" --email "tester@example.com"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			groupID := strings.TrimSpace(*group)
			if groupID == "" {
				return d.RequiredFlag("--group")
			}

			testerIDs := shared.SplitCSV(tester.String())
			testerEmails := shared.SplitCSV(email.String())
			if len(testerIDs) == 0 && len(testerEmails) == 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --tester or --email is required")
				return shared.MissingRequiredUsageError("")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("beta-groups add-testers: %w", err)
			}

			emailsByID := map[string]string{}
			if len(testerEmails) > 0 {
				groupAppCtx, groupAppCancel := d.Timeout(ctx)
				groupApp, err := client.GetBetaGroupApp(groupAppCtx, groupID)
				groupAppCancel()
				if err != nil {
					return fmt.Errorf("beta-groups add-testers: failed to resolve app for group: %w", err)
				}
				appID := strings.TrimSpace(groupApp.Data.ID)
				if appID == "" {
					return fmt.Errorf("beta-groups add-testers: group %q has empty app ID", groupID)
				}

				resolvedIDs, err := resolveBetaGroupTesterEmails(ctx, d, client, appID, groupID, testerEmails)
				if err != nil {
					return err
				}
				testerIDs = append(testerIDs, resolvedIDs...)
				for index, testerEmail := range deduplicateEmailsCaseInsensitive(testerEmails) {
					if index < len(resolvedIDs) {
						emailsByID[resolvedIDs[index]] = testerEmail
					}
				}
			}

			if len(testerIDs) == 0 {
				return fmt.Errorf("beta-groups add-testers: no tester IDs resolved")
			}
			seen := make(map[string]struct{}, len(testerIDs))
			deduped := make([]string, 0, len(testerIDs))
			for _, testerID := range testerIDs {
				trimmed := strings.TrimSpace(testerID)
				if trimmed == "" {
					continue
				}
				if _, ok := seen[trimmed]; ok {
					continue
				}
				seen[trimmed] = struct{}{}
				deduped = append(deduped, trimmed)
			}
			testerIDs = deduped

			addCtx, addCancel := d.Timeout(ctx)
			addErr := client.AddBetaTestersToGroup(addCtx, groupID, testerIDs)
			addCancel()
			if addErr != nil {
				if !isHTTPConflict(addErr) {
					return fmt.Errorf("beta-groups add-testers: failed to add testers: %w", addErr)
				}

				membership, readBackErr := readBackBetaGroupMembership(ctx, d, client, groupID, testerIDs)
				if readBackErr != nil {
					return fmt.Errorf(
						"beta-groups add-testers: failed to add testers: %w (read-back of group membership failed: %w)",
						addErr,
						readBackErr,
					)
				}
				if !membership.satisfied() {
					onlyTester := ""
					if len(membership.missing) == 1 {
						onlyTester = membership.missing[0]
					}
					refusal := fmt.Errorf("beta-groups add-testers: failed to add testers: %w%s", addErr, membership.diagnostic(emailsByID))
					explained := explainGroupRefusal(ctx, d, client, refusal, onlyTester, emailsByID[onlyTester], []string{groupID})
					if _, hinted := errors.AsType[*shared.HintedError](explained); !hinted {
						return explainBatchRefusal(explained, addErr, membership)
					}
					return explained
				}

				result := &asc.BetaGroupTestersUpdateResult{
					GroupID:        groupID,
					TesterIDs:      testerIDs,
					Action:         asc.BetaGroupTestersActionSkipped,
					AlreadyPresent: true,
				}
				if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
					return err
				}

				fmt.Fprintf(
					d.IO.ErrOut,
					"Skipped: %d tester(s) already in group %s (%s)\n",
					len(membership.present),
					groupID,
					strings.Join(membership.present, ", "),
				)
				return nil
			}

			result := &asc.BetaGroupTestersUpdateResult{
				GroupID:   groupID,
				TesterIDs: testerIDs,
				Action:    asc.BetaGroupTestersActionAdded,
			}
			if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
				return err
			}

			fmt.Fprintf(d.IO.ErrOut, "Successfully added %d tester(s) to group %s\n", len(testerIDs), groupID)
			return nil
		},
	}
}

const betaTesterEmailLookupChunkSize = 20

func deduplicateEmailsCaseInsensitive(emails []string) []string {
	seen := make(map[string]struct{}, len(emails))
	deduped := make([]string, 0, len(emails))
	for _, raw := range emails {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, trimmed)
	}
	return deduped
}

func betaGroupsTesterEmailNotFoundError(testerEmail, appID, groupID string) error {
	notFound := fmt.Errorf(
		"beta-groups add-testers: tester email %q not found for app %q\nHint: invite them first with: asc testflight testers add --app %q --email %s --group %q",
		testerEmail, appID, appID, shared.ShellQuoteFlagValueOr(testerEmail, "EMAIL"), groupID,
	)
	return shared.WithDiagnostic(shared.NewValidationError(notFound), shared.DiagnosticResourceNotFound, "--email")
}

func resolveBetaGroupTesterEmails(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	appID string,
	groupID string,
	emails []string,
) ([]string, error) {
	uniqueEmails := deduplicateEmailsCaseInsensitive(emails)
	if len(uniqueEmails) == 0 {
		return nil, nil
	}

	if len(uniqueEmails) == 1 {
		testerEmail := uniqueEmails[0]
		lookupCtx, cancel := d.Timeout(ctx)
		resp, err := client.GetBetaTesters(
			lookupCtx,
			appID,
			asc.WithBetaTestersEmail(testerEmail),
			asc.Limit[asc.BetaTestersOption](2),
		)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("beta-groups add-testers: failed to resolve tester email %q: %w", testerEmail, err)
		}
		if resp == nil {
			return nil, fmt.Errorf("beta-groups add-testers: empty tester response for email %q", testerEmail)
		}
		pageHasNext := strings.TrimSpace(resp.Links.Next) != ""
		if len(resp.Data) == 0 && !pageHasNext {
			return nil, betaGroupsTesterEmailNotFoundError(testerEmail, appID, groupID)
		}
		if len(resp.Data) > 1 || pageHasNext {
			return nil, d.AmbiguousUsageError(fmt.Errorf("%s: %w", shared.RewriteUsageMessage(ctx, "beta-groups add-testers"), &shared.AmbiguousSelectionError{
				Kind:                "tester",
				Description:         fmt.Sprintf("email %q", testerEmail),
				Flag:                "--tester",
				Candidates:          shared.BetaTesterCandidates(resp.Data),
				CandidatesAreSample: pageHasNext,
			}))
		}
		return []string{resp.Data[0].ID}, nil
	}

	resolved := make([]string, 0, len(uniqueEmails))
	for chunk := range slices.Chunk(uniqueEmails, betaTesterEmailLookupChunkSize) {
		emailFilter := strings.Join(chunk, ",")
		lookupCtx, cancel := d.Timeout(ctx)
		first, err := client.GetBetaTesters(
			lookupCtx,
			appID,
			asc.WithBetaTestersEmail(emailFilter),
			asc.Limit[asc.BetaTestersOption](200),
		)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("beta-groups add-testers: failed to resolve tester emails %q: %w", emailFilter, err)
		}
		if first == nil {
			return nil, fmt.Errorf("beta-groups add-testers: empty tester response for emails %q", emailFilter)
		}

		all, err := asc.PaginateAll(ctx, first, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			canonical, err := shared.BindCollectionNextURL(ctx, client, nextURL, "/v1/betaTesters", url.Values{
				"filter[apps]": {appID}, "filter[email]": {emailFilter},
			})
			if err != nil {
				return nil, err
			}
			pageCtx, pageCancel := d.Timeout(ctx)
			defer pageCancel()
			return client.GetBetaTesters(pageCtx, appID, asc.NextURL[asc.BetaTestersOption](canonical))
		})
		if err != nil {
			return nil, fmt.Errorf("beta-groups add-testers: failed to resolve tester emails %q: %w", emailFilter, err)
		}
		resp, ok := all.(*asc.BetaTestersResponse)
		if !ok || resp == nil {
			return nil, fmt.Errorf("beta-groups add-testers: empty tester response for emails %q", emailFilter)
		}

		matchesByEmail := make(map[string][]asc.Resource[asc.BetaTesterAttributes], len(chunk))
		seenIDs := make(map[string]struct{}, len(resp.Data))
		for _, tester := range resp.Data {
			key := strings.ToLower(strings.TrimSpace(tester.Attributes.Email))
			if key == "" {
				continue
			}
			if _, seen := seenIDs[tester.ID]; seen {
				continue
			}
			seenIDs[tester.ID] = struct{}{}
			matchesByEmail[key] = append(matchesByEmail[key], tester)
		}

		for _, testerEmail := range chunk {
			matches := matchesByEmail[strings.ToLower(testerEmail)]
			if len(matches) == 0 {
				return nil, betaGroupsTesterEmailNotFoundError(testerEmail, appID, groupID)
			}
			if len(matches) > 1 {
				return nil, d.AmbiguousUsageError(fmt.Errorf("%s: %w", shared.RewriteUsageMessage(ctx, "beta-groups add-testers"), &shared.AmbiguousSelectionError{
					Kind:        "tester",
					Description: fmt.Sprintf("email %q", testerEmail),
					Flag:        "--tester",
					Candidates:  shared.BetaTesterCandidates(matches),
				}))
			}
			resolved = append(resolved, matches[0].ID)
		}
	}

	return resolved, nil
}

// newBetaGroupsRemoveTestersCommand returns the beta groups remove-testers subcommand built on d.
func newBetaGroupsRemoveTestersCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("remove-testers", flag.ExitOnError)

	group := shared.BindResourceIDFlag(fs, "group", "betaGroups", "Beta group ID")
	shared.BindFlagAlias(fs, "group-id", "group")
	tester := shared.BindOnceCSVFlag(fs, "tester", "Beta tester ID(s), comma-separated")
	confirm := fs.Bool("confirm", false, "Confirm removal")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "remove-testers",
		ShortUsage: "asc testflight beta-groups remove-testers --group \"GROUP_ID\" --tester \"TESTER_ID[,TESTER_ID...]\" --confirm",
		ShortHelp:  "Remove beta testers from a beta group.",
		LongHelp: `Remove beta testers from a beta group.

Examples:
  asc testflight beta-groups remove-testers --group "GROUP_ID" --tester "TESTER_ID" --confirm
  asc testflight beta-groups remove-testers --group "GROUP_ID" --tester "TESTER_ID1,TESTER_ID2" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			groupID := strings.TrimSpace(*group)
			if groupID == "" {
				return d.RequiredFlag("--group")
			}

			testerIDs := shared.SplitCSV(tester.String())
			if len(testerIDs) == 0 {
				return d.RequiredFlag("--tester")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("beta-groups remove-testers: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if err := client.RemoveBetaTestersFromGroup(requestCtx, groupID, testerIDs); err != nil {
				return fmt.Errorf("beta-groups remove-testers: failed to remove testers: %w", err)
			}

			result := &asc.BetaGroupTestersUpdateResult{
				GroupID:   groupID,
				TesterIDs: testerIDs,
				Action:    asc.BetaGroupTestersActionRemoved,
			}
			if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
				return err
			}

			fmt.Fprintf(d.IO.ErrOut, "Successfully removed %d tester(s) from group %s\n", len(testerIDs), groupID)
			return nil
		},
	}
}
