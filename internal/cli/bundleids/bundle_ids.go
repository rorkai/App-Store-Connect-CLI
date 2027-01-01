package bundleids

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

// NewBundleIDsCommand returns the bundle IDs command with subcommands.
func NewBundleIDsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "bundle-ids",
		ShortUsage: "asc bundle-ids <subcommand> [flags]",
		ShortHelp:  "Manage bundle IDs and capabilities.",
		LongHelp: `Manage bundle IDs and capabilities.

Examples:
  asc bundle-ids list
  asc bundle-ids view --id "BUNDLE_ID"
  asc bundle-ids app view --id "BUNDLE_ID"
  asc bundle-ids profiles list --id "BUNDLE_ID"
  asc bundle-ids create --identifier "com.example.app" --name "Example" --platform IOS
  asc bundle-ids update --id "BUNDLE_ID" --name "New Name"
  asc bundle-ids delete --id "BUNDLE_ID" --confirm
  asc bundle-ids capabilities list --bundle "BUNDLE_RESOURCE_ID"`,
	},
		newBundleIDsListCommand(d),
		newBundleIDsGetCommand(d),
		newBundleIDsAppCommand(d),
		newBundleIDsProfilesCommand(d),
		newBundleIDsCreateCommand(d),
		newBundleIDsUpdateCommand(d),
		newBundleIDsDeleteCommand(d),
		newBundleIDsCapabilitiesCommand(d),
	)
}

// newBundleIDsListCommand returns the bundle IDs list subcommand.
func newBundleIDsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	name := fs.String("name", "", "Filter by name(s), comma-separated")
	platform := fs.String("platform", "", "Filter by platform(s), comma-separated: "+strings.Join(shared.BundleIDPlatformList(), ", "))
	identifier := fs.String("identifier", "", "Filter by identifier(s), comma-separated")
	seedID := fs.String("seed-id", "", "Filter by seed ID(s), comma-separated")
	ids := fs.String("id", "", "Filter by bundle ID(s), comma-separated")
	sort := fs.String("sort", "", "Sort by (comma-separated): "+strings.Join(bundleIDSortValues(), ", "))
	fields := fs.String("fields", "", "Fields to include: "+strings.Join(bundleIDFieldsList(), ", "))
	profileFields := fs.String("profile-fields", "", "Profile fields to include: "+strings.Join(bundleIDProfileFieldsList(), ", "))
	capabilityFields := fs.String("capability-fields", "", "Capability fields to include: "+strings.Join(bundleIDCapabilityFieldsList(), ", "))
	appFields := fs.String("app-fields", "", "Not available: App Store Connect does not return apps with bundle IDs; use asc bundle-ids app view")
	include := fs.String("include", "", "Include relationships: "+strings.Join(bundleIDIncludeList(), ", "))
	profilesLimit := fs.Int("profiles-limit", 0, "Maximum included profiles (1-50)")
	capabilitiesLimit := fs.Int("capabilities-limit", 0, "Maximum included capabilities (1-50)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc bundle-ids list [flags]",
		ShortHelp:  "List bundle IDs.",
		LongHelp: `List bundle IDs.

Examples:
  asc bundle-ids list
  asc bundle-ids list --name "Example"
  asc bundle-ids list --identifier "com.example.app"
  asc bundle-ids list --platform IOS
  asc bundle-ids list --include profiles --profile-fields "name,expirationDate"
  asc bundle-ids list --limit 10
  asc bundle-ids list --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "bundle-ids list", 200, "name", "platform", "identifier", "seed-id", "id", "sort", "fields", "profile-fields", "capability-fields", "app-fields", "include", "profiles-limit", "capabilities-limit", "limit"); err != nil {
				return err
			}
			profilesLimitSet := shared.FlagProvided(fs, "profiles-limit")
			capabilitiesLimitSet := shared.FlagProvided(fs, "capabilities-limit")
			if profilesLimitSet && (*profilesLimit < 1 || *profilesLimit > 50) {
				return fmt.Errorf("bundle-ids list: %w", d.InvalidUsageError("--profiles-limit must be between 1 and 50"))
			}
			if capabilitiesLimitSet && (*capabilitiesLimit < 1 || *capabilitiesLimit > 50) {
				return fmt.Errorf("bundle-ids list: %w", d.InvalidUsageError("--capabilities-limit must be between 1 and 50"))
			}
			sortValue, err := normalizeBundleIDSort(*sort)
			if err != nil {
				return fmt.Errorf("bundle-ids list: %w", d.UsageErr(err))
			}

			platformValues, err := normalizeBundleIDListPlatforms(shared.SplitCSV(*platform))
			if err != nil {
				return fmt.Errorf("bundle-ids list: %w", d.UsageErr(err))
			}
			switch {
			case slices.Contains(shared.SplitCSV(*include), "app"):
				return bundleIDsListAppUnavailableUsageError(d, "--include")
			case slices.Contains(shared.SplitCSV(*fields), "app"):
				return bundleIDsListAppUnavailableUsageError(d, "--fields")
			case strings.TrimSpace(*appFields) != "":
				return bundleIDsListAppUnavailableUsageError(d, "--app-fields")
			}
			fieldValues, err := shared.NormalizeSelection(*fields, bundleIDFieldsList(), "--fields")
			if err != nil {
				return fmt.Errorf("bundle-ids list: %w", d.UsageErr(err))
			}
			profileFieldValues, err := shared.NormalizeSelection(*profileFields, bundleIDProfileFieldsList(), "--profile-fields")
			if err != nil {
				return fmt.Errorf("bundle-ids list: %w", d.UsageErr(err))
			}
			capabilityFieldValues, err := shared.NormalizeSelection(*capabilityFields, bundleIDCapabilityFieldsList(), "--capability-fields")
			if err != nil {
				return fmt.Errorf("bundle-ids list: %w", d.UsageErr(err))
			}
			includeValues, err := shared.NormalizeSelection(*include, bundleIDIncludeList(), "--include")
			if err != nil {
				return fmt.Errorf("bundle-ids list: %w", d.UsageErr(err))
			}
			if len(profileFieldValues) > 0 && !shared.HasInclude(includeValues, "profiles") {
				return bundleIDsListIncludeRequirementUsageError(d, "--profile-fields", "--profile-fields requires --include profiles")
			}
			if len(capabilityFieldValues) > 0 && !shared.HasInclude(includeValues, "bundleIdCapabilities") {
				return bundleIDsListIncludeRequirementUsageError(d, "--capability-fields", "--capability-fields requires --include bundleIdCapabilities")
			}
			if profilesLimitSet && !shared.HasInclude(includeValues, "profiles") {
				return bundleIDsListIncludeRequirementUsageError(d, "--profiles-limit", "--profiles-limit requires --include profiles")
			}
			if capabilitiesLimitSet && !shared.HasInclude(includeValues, "bundleIdCapabilities") {
				return bundleIDsListIncludeRequirementUsageError(d, "--capabilities-limit", "--capabilities-limit requires --include bundleIdCapabilities")
			}

			opts := []asc.BundleIDsOption{
				asc.WithBundleIDsFilterNames(shared.SplitCSV(*name)),
				asc.WithBundleIDsFilterPlatforms(platformValues),
				asc.WithBundleIDsFilterIdentifier(*identifier),
				asc.WithBundleIDsFilterSeedIDs(shared.SplitCSV(*seedID)),
				asc.WithBundleIDsFilterIDs(shared.SplitCSV(*ids)),
				asc.WithBundleIDsSort(sortValue),
				asc.WithBundleIDsFields(fieldValues),
				asc.WithBundleIDsProfilesFields(profileFieldValues),
				asc.WithBundleIDsCapabilitiesFields(capabilityFieldValues),
				asc.WithBundleIDsInclude(includeValues),
				asc.WithBundleIDsProfilesLimit(*profilesLimit),
				asc.WithBundleIDsCapabilitiesLimit(*capabilitiesLimit),
				asc.Limit[asc.BundleIDsOption](*limit),
				asc.NextURL[asc.BundleIDsOption](*next),
				asc.WithBundleIDsSplitPagination(*paginate),
			}
			if err := asc.ValidateBundleIDsRequest(opts...); err != nil {
				if asc.IsBundleIDsPaginationRequired(err) {
					return bundleIDsListPaginateRequirementUsageError(d)
				}
				return bundleIDsListRequestValidationUsageError(d, err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("bundle-ids list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.BundleIDsOption](200))
				firstPage, err := client.GetBundleIDs(requestCtx, paginateOpts...)
				if err != nil {
					return fmt.Errorf("bundle-ids list: failed to fetch: %w", err)
				}

				paginated, err := asc.PaginateBundleIDs(requestCtx, firstPage, func(ctx context.Context, nextURL string) (*asc.BundleIDsResponse, error) {
					return client.GetBundleIDs(ctx, asc.NextURL[asc.BundleIDsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("bundle-ids list: %w", err)
				}

				return d.PrintOutput(paginated, *output.Output, *output.Pretty)
			}

			resp, err := client.GetBundleIDs(requestCtx, opts...)
			if err != nil {
				return fmt.Errorf("bundle-ids list: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func bundleIDsListAppUnavailableUsageError(d *shared.Deps, parameter string) error {
	const recovery = "App Store Connect does not return apps with bundle IDs. View the app of one bundle ID with asc bundle-ids app view --id BUNDLE_RESOURCE_ID."
	return shared.WithJSONRecoveryHint(bundleIDsListIncludeRequirementUsageError(d, parameter, parameter+" cannot select the app. "+recovery), recovery)
}

func bundleIDsListIncludeRequirementUsageError(d *shared.Deps, parameter, message string) error {
	fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
	return shared.WithDiagnostic(
		shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message),
		shared.DiagnosticInvalidInput,
		parameter,
	)
}

func bundleIDsListPaginateRequirementUsageError(d *shared.Deps) error {
	const message = "split identifier filter requires --paginate because multiple continuation URLs cannot be represented"
	fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
	return shared.WithDiagnostic(
		shared.NewReportedUsageError(shared.UsageErrorMissingRequired, message),
		shared.DiagnosticRequiredInputMissing,
		"--paginate",
	)
}

func bundleIDsListRequestValidationUsageError(d *shared.Deps, err error) error {
	message := strings.TrimPrefix(strings.TrimSpace(err.Error()), "bundleIds: ")
	fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
	return shared.WithDiagnostic(
		shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message),
		shared.DiagnosticInvalidInput,
		"",
	)
}

// newBundleIDsGetCommand returns the bundle IDs get subcommand.
func newBundleIDsGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc bundle-ids view --id \"BUNDLE_ID\"",
		ShortHelp:  "View a bundle ID by ID.",
		LongHelp: `View a bundle ID by ID.

Examples:
  asc bundle-ids view --id "BUNDLE_ID"
  asc bundle-ids view --id "com.example.app"`,
		IDUsage: "Bundle ID resource ID or identifier",
		IDType:  "bundleIds",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			id, err := shared.ResolveDottedBundleID(ctx, client, id, "--id")
			if err != nil {
				return nil, err
			}
			return client.GetBundleID(ctx, id)
		},
	})
}

// newBundleIDsCreateCommand returns the bundle IDs create subcommand.
func newBundleIDsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	identifier := fs.String("identifier", "", "Bundle ID identifier (e.g., com.example.app)")
	name := fs.String("name", "", "Bundle ID name")
	platform := fs.String("platform", "IOS", "Platform: "+strings.Join(shared.BundleIDPlatformList(), ", "))
	seedID := fs.String("seed-id", "", "App ID prefix (seedId); omit for Apple's default")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc bundle-ids create --identifier \"com.example.app\" --name \"Example\" [--platform IOS] [--seed-id SEED_ID]",
		ShortHelp:  "Create a bundle ID.",
		LongHelp: `Create a bundle ID.

Examples:
  asc bundle-ids create --identifier "com.example.app" --name "Example" --platform IOS
  asc bundle-ids create --identifier "com.example.app" --name "Example" --seed-id "ABCDE12345"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			identifierValue := strings.TrimSpace(*identifier)
			if identifierValue == "" {
				return d.RequiredFlag("--identifier")
			}
			nameValue := strings.TrimSpace(*name)
			if nameValue == "" {
				return d.RequiredFlag("--name")
			}
			platformValue, err := shared.NormalizeBundleIDPlatform("--platform", *platform)
			if err != nil {
				return fmt.Errorf("bundle-ids create: %w", d.UsageErr(err))
			}
			seedIDValue := strings.TrimSpace(*seedID)
			seedIDSet := shared.FlagProvided(fs, "seed-id")
			if seedIDSet && seedIDValue == "" {
				return fmt.Errorf("bundle-ids create: %w", d.InvalidUsageError("--seed-id must not be empty"))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("bundle-ids create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.BundleIDCreateAttributes{
				Name:       nameValue,
				Identifier: identifierValue,
				Platform:   platformValue,
				SeedID:     seedIDValue,
			}
			resp, err := client.CreateBundleID(requestCtx, attrs)
			if err != nil {
				err = fmt.Errorf("bundle-ids create: failed to create: %w", err)
				if errors.Is(err, asc.ErrConflict) {
					return explainBundleIDCreateConflict(requestCtx, client, identifierValue, platformValue, err)
				}
				return err
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// explainBundleIDCreateConflict reads the team's bundle IDs after Apple
// refuses a create with 409, because Apple's error does not say whether this
// team already registered the identifier. When the read fails, the error keeps
// the general conflict hint, which lists every cause.
func explainBundleIDCreateConflict(ctx context.Context, client *asc.Client, identifier string, platform asc.BundleIDPlatform, err error) error {
	existing, lookupErr := shared.FindUniqueBundleID(ctx, client, identifier, "", platform, asc.BundleIDPlatformUniversal)
	var platformErr *shared.BundleIDPlatformError
	switch {
	case errors.As(lookupErr, &platformErr):
		registered := make([]string, 0, len(platformErr.Registered))
		for _, value := range platformErr.Registered {
			registered = append(registered, string(value))
		}
		hint := fmt.Sprintf("This team registered %s only for %s. Inspect it with `asc bundle-ids list --identifier %s` before choosing a different --identifier.", identifier, strings.Join(registered, " and "), identifier)
		return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint},
			"This team registered this identifier only for another platform. Inspect it with `asc bundle-ids list --identifier IDENTIFIER` before choosing a different --identifier.")
	case lookupErr == nil && existing != nil:
		id := strings.TrimSpace(existing.Data.ID)
		hint := fmt.Sprintf("This team already registered %s as bundle ID %s; use it instead of creating another (asc bundle-ids view --id %s).", identifier, id, id)
		return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint},
			"This team already registered this identifier. Find its bundle ID with `asc bundle-ids list --identifier IDENTIFIER` and use it instead of creating another.")
	case errors.Is(lookupErr, shared.ErrBundleIDNotFound):
		const hint = "No bundle ID on this team uses this identifier, so another team registered it or Apple refused the --name. Choose a different --identifier, or use only letters, digits and spaces in --name (no non-ASCII letters or characters such as @ & * ' \")."
		return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, hint)
	default:
		return err
	}
}

// newBundleIDsUpdateCommand returns the bundle IDs update subcommand.
func newBundleIDsUpdateCommand(d *shared.Deps) *ffcli.Command {
	var attrs asc.BundleIDUpdateAttributes
	return shared.BuildUpdateCommand(shared.WriteCommandConfig{
		Name:       "update",
		ShortUsage: "asc bundle-ids update --id \"BUNDLE_ID\" --name \"New Name\"",
		ShortHelp:  "Update a bundle ID.",
		LongHelp: `Update a bundle ID.

Examples:
  asc bundle-ids update --id "BUNDLE_ID" --name "New Name"`,
		IDUsage: "Bundle ID resource ID or identifier",
		IDType:  "bundleIds",
		Fields: []shared.AttributeFlag{
			shared.RequiredStringFlag(&attrs.Name, "name", "Bundle ID name"),
		},
		Deps: d,
		Send: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			id, err := shared.ResolveDottedBundleID(ctx, client, id, "--id")
			if err != nil {
				return nil, err
			}
			return client.UpdateBundleID(ctx, id, attrs)
		},
	})
}

// newBundleIDsDeleteCommand returns the bundle IDs delete subcommand.
func newBundleIDsDeleteCommand(d *shared.Deps) *ffcli.Command {
	var deletedID string
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:       d,
		Name:       "delete",
		ShortUsage: "asc bundle-ids delete --id \"BUNDLE_ID\" --confirm",
		ShortHelp:  "Delete a bundle ID.",
		LongHelp: `Delete a bundle ID.

Examples:
  asc bundle-ids delete --id "BUNDLE_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "Bundle ID resource ID or identifier",
		IDType:  "bundleIds",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			resolved, err := shared.ResolveDottedBundleID(ctx, client, id, "--id")
			if err != nil {
				return err
			}
			deletedID = resolved
			return client.DeleteBundleID(ctx, resolved)
		},
		Result: func(string) any {
			return &asc.DeleteResult{ID: deletedID, Deleted: true}
		},
	})
}

func normalizeBundleIDListPlatforms(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}

	normalized := make([]string, 0, len(values))
	for _, value := range values {
		platform, err := shared.NormalizeBundleIDPlatform("--platform", value)
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, string(platform))
	}
	return normalized, nil
}

func normalizeBundleIDSort(value string) (string, error) {
	values := shared.SplitCSV(value)
	for _, item := range values {
		if err := shared.ValidateSort(item, bundleIDSortValues()...); err != nil {
			return "", err
		}
	}
	return strings.Join(values, ","), nil
}

func bundleIDSortValues() []string {
	return []string{
		"name", "-name",
		"platform", "-platform",
		"identifier", "-identifier",
		"seedId", "-seedId",
		"id", "-id",
	}
}

func bundleIDFieldsList() []string {
	// Apple rejects the published value app: 400 "'app' does not exist".
	return []string{"name", "platform", "identifier", "seedId", "profiles", "bundleIdCapabilities"}
}

func bundleIDProfileFieldsList() []string {
	return []string{
		"name", "platform", "profileType", "profileState", "profileContent", "uuid",
		"createdDate", "expirationDate", "bundleId", "devices", "certificates",
	}
}

func bundleIDCapabilityFieldsList() []string {
	return []string{"capabilityType", "settings"}
}

func bundleIDIncludeList() []string {
	// Apple rejects the published value app: 400 "'app' does not exist".
	return []string{"profiles", "bundleIdCapabilities"}
}
