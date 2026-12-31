package profiles

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/signing"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// NewProfilesCommand returns the profiles command group built on d.
func NewProfilesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "profiles",
		ShortUsage: "asc profiles <subcommand> [flags]",
		ShortHelp:  "Manage provisioning profiles.",
		LongHelp: `Manage provisioning profiles.

Examples:
  asc profiles list
  asc profiles list --profile-type IOS_APP_DEVELOPMENT
  asc profiles view --id "PROFILE_ID"
  asc profiles view --id "PROFILE_ID" --include bundleId,certificates,devices
  asc profiles create --name "Profile" --profile-type IOS_APP_DEVELOPMENT --bundle "BUNDLE_ID" --certificate "CERT_ID"
  asc profiles delete --id "PROFILE_ID" --confirm
  asc profiles download --id "PROFILE_ID" --output "./profile.mobileprovision"
  asc profiles inspect --path "./profile.provisionprofile"
  asc profiles links bundle-id --id "PROFILE_ID"
  asc profiles links certificates --id "PROFILE_ID"
  asc profiles links devices --id "PROFILE_ID"`,
	},
		newProfilesListCommand(d),
		newProfilesGetCommand(d),
		newProfilesRelationshipsCommand(d),
		newProfilesCreateCommand(d),
		newProfilesDeleteCommand(d),
		newProfilesDownloadCommand(d),
		newProfilesInspectCommand(d),
		newProfilesLocalCommand(d),
	)
}

// newProfilesListCommand returns the profiles list subcommand.
func newProfilesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	name := fs.String("name", "", "Filter by profile name(s), comma-separated")
	ids := fs.String("id", "", "Filter by profile ID(s), comma-separated")
	profileType := fs.String("profile-type", "", "Filter by profile type(s), comma-separated")
	profileState := fs.String("profile-state", "", "Filter by profile state(s): ACTIVE, INVALID (default: ACTIVE,INVALID)")
	includeStale := fs.Bool("include-stale", false, "Add a Stale column to table or markdown output (not supported with JSON)")
	staleOnly := fs.Bool("stale-only", false, "Read every page and show only expired or invalid profiles (computed view)")
	sort := fs.String("sort", "", "Sort by: "+strings.Join(profileSortList(), ", "))
	fields := fs.String("fields", "", "Fields to include: "+strings.Join(profileFieldsList(), ", "))
	bundleIDFields := fs.String("bundle-id-fields", "", "Bundle ID fields to include: "+strings.Join(profileBundleIDFieldsList(), ", "))
	deviceFields := fs.String("device-fields", "", "Device fields to include: "+strings.Join(profileDeviceFieldsList(), ", "))
	certificateFields := fs.String("certificate-fields", "", "Certificate fields to include: "+strings.Join(profileCertificateFieldsList(), ", "))
	include := fs.String("include", "", "Include related resources: "+strings.Join(profileIncludeList(), ", "))
	devicesLimit := fs.Int("limit-devices", 0, "Maximum included devices (1-50)")
	certificatesLimit := fs.Int("limit-certificates", 0, "Maximum included certificates (1-50)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc profiles list [flags]",
		ShortHelp:  "List provisioning profiles.",
		LongHelp: `List provisioning profiles.

Examples:
  asc profiles list
  asc profiles list --name "Profile"
  asc profiles list --id "PROFILE_ID"
  asc profiles list --profile-type IOS_APP_DEVELOPMENT
  asc profiles list --profile-state INVALID
  asc profiles list --include devices --device-fields name,udid --limit-devices 25
  asc profiles list --paginate
  asc profiles list --stale-only
  asc profiles list --include-stale --output table

--stale-only always reads every page, then keeps profiles that are INVALID or
whose expiration date has passed. Its JSON keeps Apple's envelope shape, but it
is a computed view: meta and pagination links are dropped because they describe
the unfiltered list, and included resources are limited to those the stale
profiles reference. It cannot be combined with --next. With --fields, both
--stale-only and --include-stale need profileState and expirationDate.
--include-stale adds a Stale column to table and markdown output only.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "profiles list", 200, "name", "id", "profile-type", "profile-state", "sort", "fields", "bundle-id-fields", "device-fields", "certificate-fields", "include", "limit-devices", "limit-certificates", "limit", "stale-only"); err != nil {
				return err
			}
			if *includeStale {
				if normalized := shared.NormalizeOutputFormat(*output.Output); normalized != "table" && normalized != "markdown" {
					const message = "--include-stale requires --output table or markdown"
					fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
					return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
				}
			}
			provided := map[string]bool{}
			fs.Visit(func(parsed *flag.Flag) {
				provided[parsed.Name] = true
			})
			for _, selector := range []struct {
				name  string
				value string
			}{
				{name: "name", value: *name},
				{name: "id", value: *ids},
				{name: "profile-type", value: *profileType},
				{name: "profile-state", value: *profileState},
				{name: "sort", value: *sort},
				{name: "fields", value: *fields},
				{name: "bundle-id-fields", value: *bundleIDFields},
				{name: "device-fields", value: *deviceFields},
				{name: "certificate-fields", value: *certificateFields},
				{name: "include", value: *include},
			} {
				if provided[selector.name] && len(shared.SplitCSV(selector.value)) == 0 {
					return d.InvalidUsageErrorf("profiles list: --%s must not be empty", selector.name)
				}
			}
			if shared.FlagProvided(fs, "limit-devices") && (*devicesLimit < 1 || *devicesLimit > 50) {
				return d.InvalidUsageError("profiles list: --limit-devices must be between 1 and 50")
			}
			if shared.FlagProvided(fs, "limit-certificates") && (*certificatesLimit < 1 || *certificatesLimit > 50) {
				return d.InvalidUsageError("profiles list: --limit-certificates must be between 1 and 50")
			}

			profileSort, err := normalizeProfileSort(*sort)
			if err != nil {
				return d.UsageErr(fmt.Errorf("profiles list: %w", err))
			}
			profileFields, err := shared.NormalizeSelection(*fields, profileFieldsList(), "--fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("profiles list: %w", err))
			}
			if (*staleOnly || *includeStale) && len(profileFields) > 0 &&
				(!slices.Contains(profileFields, "profileState") || !slices.Contains(profileFields, "expirationDate")) {
				const message = "--stale-only and --include-stale require --fields to include profileState and expirationDate"
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
			}
			bundleIDFieldsValue, err := shared.NormalizeSelection(*bundleIDFields, profileBundleIDFieldsList(), "--bundle-id-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("profiles list: %w", err))
			}
			deviceFieldsValue, err := shared.NormalizeSelection(*deviceFields, profileDeviceFieldsList(), "--device-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("profiles list: %w", err))
			}
			certificateFieldsValue, err := shared.NormalizeSelection(*certificateFields, profileCertificateFieldsList(), "--certificate-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("profiles list: %w", err))
			}
			includeValues, err := normalizeProfileInclude(*include)
			if err != nil {
				return d.UsageErr(fmt.Errorf("profiles list: %w", err))
			}
			if len(bundleIDFieldsValue) > 0 && !shared.HasInclude(includeValues, "bundleId") {
				const message = "--bundle-id-fields requires --include bundleId"
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
			}
			if len(deviceFieldsValue) > 0 && !shared.HasInclude(includeValues, "devices") {
				const message = "--device-fields requires --include devices"
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
			}
			if len(certificateFieldsValue) > 0 && !shared.HasInclude(includeValues, "certificates") {
				const message = "--certificate-fields requires --include certificates"
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
			}
			if *devicesLimit != 0 && !shared.HasInclude(includeValues, "devices") {
				const message = "--limit-devices requires --include devices"
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
			}
			if *certificatesLimit != 0 && !shared.HasInclude(includeValues, "certificates") {
				const message = "--limit-certificates requires --include certificates"
				fmt.Fprintln(d.IO.ErrOut, "Error: "+message)
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, message)
			}

			profileTypes := shared.SplitCSVUpper(*profileType)
			profileStates, err := normalizeProfileStates(*profileState)
			if err != nil {
				return d.UsageErr(err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("profiles list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.ProfilesOption{
				asc.Limit[asc.ProfilesOption](*limit),
				asc.NextURL[asc.ProfilesOption](*next),
				asc.WithProfilesStates(profileStates),
			}
			if strings.TrimSpace(*name) != "" {
				opts = append(opts, asc.WithProfilesFilterName(*name))
			}
			if idsValue := shared.SplitCSV(*ids); len(idsValue) > 0 {
				opts = append(opts, asc.WithProfilesFilterIDs(idsValue))
			}
			if len(profileTypes) > 0 {
				opts = append(opts, asc.WithProfilesTypes(profileTypes))
			}
			if profileSort != "" {
				opts = append(opts, asc.WithProfilesSort(profileSort))
			}
			if len(profileFields) > 0 {
				if *staleOnly {
					// Apple omits the relationships of a sparse profile unless
					// the fields name them, and the stale view keeps only the
					// included resources a profile references.
					for _, name := range includeValues {
						if !slices.Contains(profileFields, name) {
							profileFields = append(profileFields, name)
						}
					}
				}
				opts = append(opts, asc.WithProfilesFields(profileFields))
			}
			if len(bundleIDFieldsValue) > 0 {
				opts = append(opts, asc.WithProfilesBundleIDFields(bundleIDFieldsValue))
			}
			if len(deviceFieldsValue) > 0 {
				opts = append(opts, asc.WithProfilesDeviceFields(deviceFieldsValue))
			}
			if len(certificateFieldsValue) > 0 {
				opts = append(opts, asc.WithProfilesCertificateFields(certificateFieldsValue))
			}
			if len(includeValues) > 0 {
				opts = append(opts, asc.WithProfilesInclude(includeValues))
			}
			if *devicesLimit > 0 {
				opts = append(opts, asc.WithProfilesDevicesLimit(*devicesLimit))
			}
			if *certificatesLimit > 0 {
				opts = append(opts, asc.WithProfilesCertificatesLimit(*certificatesLimit))
			}

			if *paginate || *staleOnly {
				paginateOpts := append(opts, asc.Limit[asc.ProfilesOption](200))
				paginated, err := d.PaginateWithSpinner(
					requestCtx,
					func(ctx context.Context) (asc.PaginatedResponse, error) {
						return client.GetProfiles(ctx, paginateOpts...)
					},
					func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetProfiles(ctx, asc.NextURL[asc.ProfilesOption](nextURL))
					},
				)
				if err != nil {
					return fmt.Errorf("profiles list: %w", err)
				}

				return printProfilesList(d, paginated, *output.Output, *output.Pretty, *includeStale, *staleOnly)
			}

			resp, err := client.GetProfiles(requestCtx, opts...)
			if err != nil {
				return fmt.Errorf("profiles list: failed to fetch: %w", err)
			}

			return printProfilesList(d, resp, *output.Output, *output.Pretty, *includeStale, *staleOnly)
		},
	}
}

func printProfilesList(d *shared.Deps, resp asc.PaginatedResponse, format string, pretty, includeStale, staleOnly bool) error {
	profiles, ok := resp.(*asc.ProfilesResponse)
	if ok && profiles != nil && staleOnly {
		profiles = staleProfilesView(profiles, d.Now())
		resp = profiles
	}
	normalized := shared.NormalizeOutputFormat(format)
	if includeStale && (normalized == "table" || normalized == "markdown") && profiles != nil {
		return d.PrintOutputWithRenderers(profiles, format, pretty, func() error {
			return printProfilesStaleTable(d, profiles)
		}, func() error {
			return printProfilesStaleMarkdown(d, profiles)
		})
	}
	return d.PrintOutput(resp, format, pretty)
}

// staleProfilesView is the computed --stale-only view: the complete profile
// list filtered to expired or INVALID profiles. Apple's paging metadata and
// pagination links describe the unfiltered list, so they are dropped.
func staleProfilesView(profiles *asc.ProfilesResponse, now time.Time) *asc.ProfilesResponse {
	filtered := make([]asc.Resource[asc.ProfileAttributes], 0, len(profiles.Data))
	for _, item := range profiles.Data {
		if asc.ProfileIsStale(item.Attributes, now) {
			filtered = append(filtered, item)
		}
	}
	return &asc.ProfilesResponse{
		Data:     filtered,
		Links:    asc.Links{Self: profiles.Links.Self},
		Included: includedReferencedBy(filtered, profiles.Included),
	}
}

// includedReferencedBy keeps only the included resources that a retained
// profile references, so the filtered view carries no orphaned entries.
func includedReferencedBy(profiles []asc.Resource[asc.ProfileAttributes], included json.RawMessage) json.RawMessage {
	if len(included) == 0 {
		return nil
	}
	type linkage struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	referenced := make(map[linkage]struct{})
	for _, profile := range profiles {
		var relationships map[string]struct {
			Data json.RawMessage `json:"data"`
		}
		if len(profile.Relationships) == 0 || json.Unmarshal(profile.Relationships, &relationships) != nil {
			continue
		}
		for _, relationship := range relationships {
			var many []linkage
			if json.Unmarshal(relationship.Data, &many) == nil {
				for _, item := range many {
					referenced[item] = struct{}{}
				}
				continue
			}
			var one linkage
			if json.Unmarshal(relationship.Data, &one) == nil && one.ID != "" {
				referenced[one] = struct{}{}
			}
		}
	}
	var resources []json.RawMessage
	if json.Unmarshal(included, &resources) != nil {
		return nil
	}
	kept := make([]json.RawMessage, 0, len(resources))
	for _, resource := range resources {
		var key linkage
		if json.Unmarshal(resource, &key) != nil {
			continue
		}
		if _, ok := referenced[key]; ok {
			kept = append(kept, resource)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return nil
	}
	return data
}

func printProfilesStaleTable(d *shared.Deps, resp *asc.ProfilesResponse) error {
	d.RenderSection("Profiles", profileStaleHeaders(), profileStaleRows(d, resp), false)
	return nil
}

func printProfilesStaleMarkdown(d *shared.Deps, resp *asc.ProfilesResponse) error {
	d.RenderSection("Profiles", profileStaleHeaders(), profileStaleRows(d, resp), true)
	return nil
}

func profileStaleHeaders() []string {
	return []string{"ID", "Name", "Type", "State", "Expiration", "Stale"}
}

func profileStaleRows(d *shared.Deps, resp *asc.ProfilesResponse) [][]string {
	rows := make([][]string, 0, len(resp.Data))
	now := d.Now()
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.Name,
			item.Attributes.ProfileType,
			string(item.Attributes.ProfileState),
			item.Attributes.ExpirationDate,
			fmt.Sprintf("%t", asc.ProfileIsStale(item.Attributes, now)),
		})
	}
	return rows
}

// newProfilesGetCommand returns the profiles view subcommand.
func newProfilesGetCommand(d *shared.Deps) *ffcli.Command {
	var (
		includeValues []string
		included      asc.IncludedFields
	)

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "view",
		ShortUsage: "asc profiles view --id \"PROFILE_ID\"",
		ShortHelp:  "View a profile by ID.",
		LongHelp: `View a profile by ID.

Examples:
  asc profiles view --id "PROFILE_ID"
  asc profiles view --id "PROFILE_ID" --include bundleId,certificates,devices`,
		IDUsage: "Profile ID",
		IDType:  "profiles",
		Deps:    d,
		Flags: func(fs *flag.FlagSet) func() error {
			include := fs.String("include", "", "Include related resources: bundleId, certificates, devices")
			includedFields := shared.BindIncludedFieldFlags(fs, map[string]string{"bundleId": "bundleIds", "certificates": "certificates", "devices": "devices"})
			return func() (err error) {
				if includeValues, err = normalizeProfileInclude(*include); err != nil {
					return d.UsageErr(fmt.Errorf("profiles view: %w", err))
				}
				included, err = includedFields.ResolveWith(d, "profiles view", "", includeValues)
				return err
			}
		},
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			opts := []asc.ProfilesOption{asc.WithIncludedFields[asc.ProfilesOption](included)}
			if len(includeValues) > 0 {
				opts = append(opts, asc.WithProfilesInclude(includeValues))
			}
			return client.GetProfile(ctx, id, opts...)
		},
	})
}

// newProfilesCreateCommand returns the profiles create subcommand.
func newProfilesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	name := fs.String("name", "", "Profile name")
	profileType := fs.String("profile-type", "", "Profile type (e.g., IOS_APP_DEVELOPMENT)")
	bundleID := shared.BindResourceIDFlag(fs, "bundle", "bundleIds", "Bundle ID resource ID or identifier")
	certificates := shared.BindOnceCSVFlag(fs, "certificate", "Certificate ID(s), comma-separated")
	devices := shared.BindOnceCSVFlag(fs, "device", "Device ID(s), comma-separated (optional)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc profiles create --name \"Profile\" --profile-type TYPE --bundle \"BUNDLE_ID\" --certificate \"CERT_ID[,CERT_ID...]\"",
		ShortHelp:  "Create a provisioning profile.",
		LongHelp: `Create a provisioning profile.

Examples:
  asc profiles create --name "Profile" --profile-type IOS_APP_DEVELOPMENT --bundle "BUNDLE_ID" --certificate "CERT_ID"
  asc profiles create --name "Profile" --profile-type IOS_APP_DEVELOPMENT --bundle "com.example.app" --certificate "CERT_ID" --device "DEVICE_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			nameValue := strings.TrimSpace(*name)
			if nameValue == "" {
				return d.RequiredFlag("--name")
			}
			if err := signing.ValidateProfileNameLength(nameValue); err != nil {
				return d.UsageErr(err)
			}
			profileTypeValue := strings.ToUpper(strings.TrimSpace(*profileType))
			if profileTypeValue == "" {
				return d.RequiredFlag("--profile-type")
			}
			bundleValue := strings.TrimSpace(*bundleID)
			if bundleValue == "" {
				return d.RequiredFlag("--bundle")
			}
			certificateIDs := shared.SplitCSV(certificates.String())
			if len(certificateIDs) == 0 {
				return d.RequiredFlag("--certificate")
			}
			deviceIDs := shared.SplitCSV(devices.String())

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("profiles create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			bundleValue, err = shared.ResolveDottedBundleID(requestCtx, client, bundleValue, "--bundle")
			if err != nil {
				return fmt.Errorf("profiles create: %w", err)
			}

			attrs := asc.ProfileCreateAttributes{
				Name:        nameValue,
				ProfileType: profileTypeValue,
			}
			resp, err := client.CreateProfile(requestCtx, attrs, bundleValue, certificateIDs, deviceIDs)
			if err != nil {
				return withProfileNameTakenHint(fmt.Errorf("profiles create: failed to create: %w", err), nameValue)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// withProfileNameTakenHint explains Apple's 409 for a profile name that any
// profile in the account already holds, an INVALID one included. Apple's own
// detail asks to remove duplicate profiles without saying which one.
func withProfileNameTakenHint(err error, name string) error {
	if !asc.IsProfileNameTakenError(err) {
		return err
	}
	const next = ", then use it, delete it with asc profiles delete --id PROFILE_ID --confirm, or rerun with a different --name."
	hint := fmt.Sprintf("Profile names are unique across the team, INVALID profiles included. Find the profile that holds this name with asc profiles list --name %s", shared.ShellQuoteFlagValueOr(name, "NAME")) + next
	const recovery = "Profile names are unique across the team, INVALID profiles included. Find the profile that holds this name with asc profiles list --name NAME" + next
	return shared.WithRecoveryHints(err, hint, recovery)
}

// newProfilesDeleteCommand returns the profiles delete subcommand.
func newProfilesDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Name:       "delete",
		ShortUsage: "asc profiles delete --id \"PROFILE_ID\" --confirm",
		ShortHelp:  "Delete a provisioning profile.",
		LongHelp: `Delete a provisioning profile.

Examples:
  asc profiles delete --id "PROFILE_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "Profile ID",
		IDType:  "profiles",
		Deps:    d,
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteProfile(ctx, id)
		},
		Result: func(id string) any {
			return &asc.DeleteResult{ID: id, Deleted: true}
		},
	})
}

// newProfilesDownloadCommand returns the profiles download subcommand.
func newProfilesDownloadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("download", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "profiles", "Profile ID")
	outputPath := fs.String("output", "", "Output .mobileprovision or .provisionprofile file path")
	shared.BindFlagAlias(fs, "output-path", "output")
	overwrite := fs.Bool("overwrite", false, "Replace an existing file at --output, or existing files in --output-dir")
	all := fs.Bool("all", false, "Download every matching profile into --output-dir")
	skipUnavailable := fs.Bool("skip-unavailable", false, "With --all: skip profiles without downloadable content and report their IDs and reasons")
	outputDir := fs.String("output-dir", "", "Directory for --all; each profile is written as <UUID>.mobileprovision or <UUID>.provisionprofile")
	profileType := fs.String("profile-type", "", "With --all: filter by profile type(s), comma-separated")
	profileState := fs.String("profile-state", "", "With --all: filter by profile state(s): ACTIVE, INVALID (default: ACTIVE)")
	name := fs.String("name", "", "With --all: filter by profile name(s), comma-separated")
	output := shared.BindMetadataOutputFlags(fs)

	return &ffcli.Command{
		Name:       "download",
		ShortUsage: "asc profiles download (--id \"PROFILE_ID\" --output ./profile.mobileprovision | --all --output-dir DIR)",
		ShortHelp:  "Download a provisioning profile.",
		LongHelp: `Download a provisioning profile.

Examples:
  asc profiles download --id "PROFILE_ID" --output "./profile.mobileprovision"
  asc profiles download --id "PROFILE_ID" --output "./profile.provisionprofile"
  asc profiles download --id "PROFILE_ID" --output "./profile.mobileprovision" --overwrite
  asc profiles download --all --output-dir "./profiles" --profile-type IOS_APP_STORE
  asc profiles download --all --output-dir "./profiles" --skip-unavailable

--all reads every page of profiles and writes each one to --output-dir as
<UUID>.mobileprovision or <UUID>.provisionprofile. It downloads only ACTIVE
profiles unless --profile-state says otherwise. Existing files stop the run
before anything is written unless --overwrite is passed.

Profiles without downloadable content also stop the run before files are
written. With --skip-unavailable, these profiles are skipped and reported
with their IDs and reasons alongside the downloaded profiles. Skips do not
fail the command; invalid content, UUIDs, and file errors still do.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectOutputFormatAsPath(*outputPath, "--output-format"); err != nil {
				return err
			}
			for _, selector := range []string{"profile-type", "profile-state", "name"} {
				if value := fs.Lookup(selector).Value.String(); shared.FlagProvided(fs, selector) && len(shared.SplitCSV(value)) == 0 {
					return shared.InvalidUsageErrorf("profiles download: --%s must not be empty", selector)
				}
			}
			if shared.FlagProvided(fs, "skip-unavailable") && !*all {
				return shared.UsageError("profiles download: --skip-unavailable requires --all")
			}
			if *all {
				if shared.FlagProvided(fs, "id", "output") {
					return shared.InvalidUsageError("profiles download: --all cannot be combined with --id or --output")
				}
				dirValue := strings.TrimSpace(*outputDir)
				if dirValue == "" {
					return shared.RequiredFlag("--output-dir")
				}
				states := []string{string(asc.ProfileStateActive)}
				if strings.TrimSpace(*profileState) != "" {
					var err error
					if states, err = normalizeProfileStates(*profileState); err != nil {
						return shared.UsageErr(err)
					}
				}
				opts := []asc.ProfilesOption{asc.Limit[asc.ProfilesOption](200), asc.WithProfilesStates(states), asc.WithProfilesFilterName(*name)}
				if types := shared.SplitCSVUpper(*profileType); len(types) > 0 {
					opts = append(opts, asc.WithProfilesTypes(types))
				}
				return downloadAllProfiles(ctx, d, dirValue, opts, *overwrite, *skipUnavailable, *output.OutputFormat, *output.Pretty)
			}
			if shared.FlagProvided(fs, "output-dir", "profile-type", "profile-state", "name") {
				return shared.UsageError("profiles download: --output-dir, --profile-type, --profile-state, and --name require --all")
			}
			idValue := strings.TrimSpace(*id)
			if idValue == "" {
				return d.RequiredFlag("--id")
			}
			pathValue := strings.TrimSpace(*outputPath)
			if pathValue == "" {
				return d.RequiredFlag("--output")
			}
			if err := checkProfileDownloadOutput(pathValue, *overwrite); err != nil {
				return fmt.Errorf("profiles download: %w", err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("profiles download: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetProfile(requestCtx, idValue)
			if err != nil {
				return fmt.Errorf("profiles download: failed to fetch: %w", err)
			}

			content := strings.TrimSpace(resp.Data.Attributes.ProfileContent)
			if content == "" {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("profiles download: profile %q has no downloadable content; check its state with asc profiles view --id %q", idValue, idValue)), shared.DiagnosticStateNotReady, "")
			}

			decoded, err := decodeProfileContent(content)
			if err != nil {
				return fmt.Errorf("profiles download: %w", err)
			}

			if err := writeDownloadedProfile(pathValue, decoded, *overwrite); err != nil {
				return fmt.Errorf("profiles download: %w", err)
			}

			result := &asc.ProfileDownloadResult{
				ID:         idValue,
				Name:       resp.Data.Attributes.Name,
				OutputPath: pathValue,
			}

			return d.PrintOutput(result, *output.OutputFormat, *output.Pretty)
		},
	}
}

func downloadAllProfiles(ctx context.Context, d *shared.Deps, dir string, opts []asc.ProfilesOption, overwrite, skipUnavailable bool, format string, pretty bool) error {
	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("profiles download: %w", err)
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	paginated, err := d.PaginateWithSpinner(requestCtx,
		func(ctx context.Context) (asc.PaginatedResponse, error) { return client.GetProfiles(ctx, opts...) },
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetProfiles(ctx, asc.NextURL[asc.ProfilesOption](nextURL))
		},
	)
	if err != nil {
		return fmt.Errorf("profiles download: %w", err)
	}
	profiles, _ := paginated.(*asc.ProfilesResponse)
	if profiles == nil {
		return fmt.Errorf("profiles download: unexpected profiles response %T", paginated)
	}

	root, err := rootfs.New(dir)
	if err != nil {
		return fmt.Errorf("profiles download: %w", err)
	}
	defer root.Close()
	result := &asc.ProfilesDownloadAllResult{OutputDir: dir, Profiles: make([]asc.ProfileDownloadAllItemResult, 0, len(profiles.Data))}
	contents := make([][]byte, 0, len(profiles.Data))
	for _, item := range profiles.Data {
		attrs := item.Attributes
		unavailable := strings.TrimSpace(attrs.ProfileContent) == ""
		if strings.TrimSpace(attrs.UUID) == "" || strings.ContainsAny(attrs.UUID, `/\`) || unavailable && !skipUnavailable {
			return shared.NewValidationError(fmt.Errorf("profiles download: profile %q has no usable UUID or downloadable content; nothing was written", item.ID))
		}
		if unavailable {
			result.Skipped = append(result.Skipped, asc.ProfileDownloadSkippedItemResult{ID: item.ID, Reason: "no downloadable content"})
			continue
		}
		decoded, err := decodeProfileContent(attrs.ProfileContent)
		if err != nil {
			return fmt.Errorf("profiles download: profile %q: %w", item.ID, err)
		}
		fileName := attrs.UUID + shared.ProvisioningProfileExtension(string(attrs.Platform), attrs.ProfileType)
		path := filepath.Join(dir, fileName)
		check := root.CheckCreateNewFile
		if overwrite {
			check = root.CheckWriteFilePreservingMode
		}
		if err := check(fileName); errors.Is(err, os.ErrExist) {
			return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("profiles download: output file %q already exists; pass --overwrite to replace it; nothing was written", path)), shared.DiagnosticResourceConflict, "--output-dir")
		} else if err != nil {
			return fmt.Errorf("profiles download: %w", err)
		}
		contents = append(contents, decoded)
		result.Profiles = append(result.Profiles, asc.ProfileDownloadAllItemResult{ID: item.ID, Name: attrs.Name, UUID: attrs.UUID, ProfileType: attrs.ProfileType, OutputPath: path})
	}

	for i, item := range result.Profiles {
		fileName := filepath.Base(item.OutputPath)
		write := root.CreateNewFile
		if overwrite {
			write = root.WriteFilePreservingMode
		}
		if err := write(fileName, contents[i], 0o644); err != nil {
			return fmt.Errorf("profiles download: %w", err)
		}
	}
	return d.PrintOutput(result, format, pretty)
}

func checkProfileDownloadOutput(path string, overwrite bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !overwrite {
		return profileOutputExistsError(path)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return shared.NewValidationError(fmt.Errorf("refusing to overwrite symlink %q", path))
	}
	if !info.Mode().IsRegular() {
		return shared.NewValidationError(fmt.Errorf("output path %q is not a regular file", path))
	}
	return nil
}

func profileOutputExistsError(path string) error {
	return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("output file %q already exists; pass --overwrite to replace it", path)), shared.DiagnosticResourceConflict, "--output")
}

func writeDownloadedProfile(path string, content []byte, overwrite bool) error {
	if !overwrite {
		err := shared.WriteProfileFile(path, content)
		if errors.Is(err, os.ErrExist) {
			return profileOutputExistsError(path)
		}
		return err
	}
	perm := os.FileMode(0o644)
	if info, err := os.Lstat(path); err == nil {
		perm &= info.Mode().Perm()
	}
	_, err := shared.SafeWriteFileNoSymlink(path, perm, true, ".asc-profile-*", ".asc-profile-backup-*", func(file *os.File) (int64, error) {
		n, err := file.Write(content)
		return int64(n), err
	})
	return err
}

func decodeProfileContent(content string) ([]byte, error) {
	normalized := strings.Join(strings.Fields(content), "")
	if normalized == "" {
		return nil, fmt.Errorf("profile content is empty")
	}
	decoded, err := base64.StdEncoding.DecodeString(normalized)
	if err != nil {
		return nil, err
	}
	return decoded, nil
}

func normalizeProfileInclude(value string) ([]string, error) {
	include := shared.SplitCSV(value)
	if len(include) == 0 {
		return nil, nil
	}
	allowed := map[string]struct{}{}
	for _, item := range profileIncludeList() {
		allowed[item] = struct{}{}
	}
	for _, item := range include {
		if _, ok := allowed[item]; !ok {
			return nil, fmt.Errorf("--include must be one of: %s", strings.Join(profileIncludeList(), ", "))
		}
	}
	return include, nil
}

func profileIncludeList() []string {
	return []string{"bundleId", "certificates", "devices"}
}

func normalizeProfileSort(value string) (string, error) {
	sortValues, err := shared.NormalizeSelection(value, profileSortList(), "--sort")
	if err != nil {
		return "", err
	}
	return strings.Join(sortValues, ","), nil
}

func profileSortList() []string {
	return []string{"name", "-name", "profileType", "-profileType", "profileState", "-profileState", "id", "-id"}
}

func profileFieldsList() []string {
	return []string{"name", "platform", "profileType", "profileState", "profileContent", "uuid", "createdDate", "expirationDate", "bundleId", "devices", "certificates"}
}

func profileBundleIDFieldsList() []string {
	// Apple rejects the published value app: 400 "'app' does not exist".
	return []string{"name", "platform", "identifier", "seedId", "profiles", "bundleIdCapabilities"}
}

func profileDeviceFieldsList() []string {
	return []string{"name", "platform", "udid", "deviceClass", "status", "model", "addedDate"}
}

func profileCertificateFieldsList() []string {
	return []string{"name", "certificateType", "displayName", "serialNumber", "platform", "expirationDate", "certificateContent", "activated", "passTypeId"}
}

func normalizeProfileStates(value string) ([]string, error) {
	states := shared.SplitCSVUpper(value)
	if len(states) == 0 {
		return defaultProfileStates(), nil
	}
	allowed := map[string]struct{}{}
	for _, item := range profileStateList() {
		allowed[item] = struct{}{}
	}
	for _, item := range states {
		if _, ok := allowed[item]; !ok {
			return nil, fmt.Errorf("--profile-state must be one of: %s", strings.Join(profileStateList(), ", "))
		}
	}
	return states, nil
}

func defaultProfileStates() []string {
	return []string{string(asc.ProfileStateActive), string(asc.ProfileStateInvalid)}
}

func profileStateList() []string {
	return []string{string(asc.ProfileStateActive), string(asc.ProfileStateInvalid)}
}
