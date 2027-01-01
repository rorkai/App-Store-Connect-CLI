package iap

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newIAPVersionLocalizationsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "versions localizations",
		Name:        "localizations",
		ShortUsage:  "asc iap versions localizations <subcommand> [flags]",
		ShortHelp:   "Manage version-scoped IAP localizations.",
		LongHelp:    "Manage version-scoped IAP localizations.",
	}, withIAPIDRecovery(newIAPVersionLocalizationsListCommand(d)), newIAPVersionLocalizationsCreateCommand(d), newIAPVersionLocalizationsViewCommand(d), newIAPVersionLocalizationsUpdateCommand(d), newIAPVersionLocalizationsDeleteCommand(d), newIAPVersionLocalizationsImportCommand(d))
}

func newIAPVersionLocalizationsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions localizations list", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "inAppPurchaseVersions", "In-app purchase version ID")
	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name; lists its newest version's localizations")
	appID := addIAPLookupAppFlag(fs)
	include := fs.String("include", "", "Include relationship: version")
	localizationFields := fs.String("localization-fields", "", "fields[inAppPurchaseLocalizations] (comma-separated)")
	versionFields := fs.String("version-fields", "", "fields[inAppPurchaseVersions] (comma-separated)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "list", ShortUsage: `asc iap versions localizations list [flags]`, ShortHelp: "List localizations for an IAP version.",
		LongHelp: `List localizations for an IAP version.

Pass --iap-id to list the localizations of the in-app purchase's newest
version: the draft being edited when there is one, else the live version.

Examples:
  asc iap versions localizations list --version-id "VERSION_ID"
  asc iap versions localizations list --iap-id "IAP_ID"`, FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "iap versions localizations list", 200, "iap-id", "app", "limit", "include", "localization-fields", "version-fields"); err != nil {
				return err
			}
			id := strings.TrimSpace(*versionID)
			iap := strings.TrimSpace(*iapID)
			if id != "" && iap != "" {
				return d.InvalidUsageError("--version-id and --iap-id are mutually exclusive")
			}
			if iap == "" && shared.FlagProvided(fs, "app") {
				return d.UsageError("--app requires --iap-id")
			}
			if id == "" && iap == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--version-id")
			}
			includes, err := shared.NormalizeSelection(*include, []string{"version"}, "--include")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap versions localizations list: %w", err))
			}
			localizationFieldValues, err := shared.NormalizeSelection(*localizationFields, iapVersionLocalizationFields, "--localization-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap versions localizations list: %w", err))
			}
			versionFieldValues, err := shared.NormalizeSelection(*versionFields, iapVersionFields, "--version-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap versions localizations list: %w", err))
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap versions localizations list: %w", err)
			}
			if iap != "" {
				id, err = resolveNewestIAPVersionID(ctx, d, client, *appID, iap)
				if err != nil {
					return fmt.Errorf("iap versions localizations list: %w", err)
				}
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			firstPageLimit := *limit
			if *paginate && firstPageLimit == 0 {
				firstPageLimit = 200
			}
			opts := []asc.IAPVersionLocalizationsOption{
				asc.Limit[asc.IAPVersionLocalizationsOption](firstPageLimit),
				asc.WithIAPVersionLocalizationsNextURL(*next),
				asc.WithIAPVersionLocalizationsInclude(includes),
				asc.WithIAPVersionLocalizationsFields(localizationFieldValues),
				asc.WithIAPVersionLocalizationsVersionFields(versionFieldValues),
			}
			resp, err := client.GetInAppPurchaseVersionLocalizations(requestCtx, id, opts...)
			if err != nil {
				return fmt.Errorf("iap versions localizations list: failed to fetch: %w", err)
			}
			if *paginate {
				aggregated, err := asc.PaginateAll(requestCtx, resp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetInAppPurchaseVersionLocalizations(ctx, id, asc.WithIAPVersionLocalizationsNextURL(nextURL))
				})
				if err != nil {
					return fmt.Errorf("iap versions localizations list: %w", err)
				}
				return d.PrintOutput(aggregated, *output.Output, *output.Pretty)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newIAPVersionLocalizationsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions localizations create", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "inAppPurchaseVersions", "In-app purchase version ID")
	name := fs.String("name", "", "Localization name")
	locale := fs.String("locale", "", "Locale (for example, en-US)")
	description := fs.String("description", "", fmt.Sprintf("Description (at most %d characters)", shared.ProductLocalizationDescriptionMaxLength))
	ifExists := shared.BindIfExistsFlag(fs, shared.IfExistsSkip)
	output := d.BindOutputFlags(fs)
	shared.SetCommandConstraints(fs, shared.ProductLocalizationDescriptionConstraints)
	return &ffcli.Command{
		Name: "create", ShortUsage: `asc iap versions localizations create --version-id "VERSION_ID" --name "Name" --locale "en-US"`, ShortHelp: "Create a localization for an IAP version.",
		LongHelp: `Create a localization for an IAP version.

--if-exists controls what happens when App Store Connect answers 409 because
the locale already exists on that version. fail (default) returns the error.
skip reads the existing localization back, prints it unchanged, and exits 0.
Any other 409 keeps failing.

Examples:
  asc iap versions localizations create --version-id "VERSION_ID" --locale "en-US" --name "Pro"`, FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			vid := strings.TrimSpace(*versionID)
			if vid == "" {
				return d.RequiredFlag("--version-id")
			}
			nameValue := strings.TrimSpace(*name)
			if nameValue == "" {
				return d.RequiredFlag("--name")
			}
			localeValue := strings.TrimSpace(*locale)
			if localeValue == "" {
				return d.RequiredFlag("--locale")
			}
			ifExistsMode, err := d.ParseIfExistsMode(*ifExists, shared.IfExistsSkip)
			if err != nil {
				if strings.EqualFold(strings.TrimSpace(*ifExists), string(shared.IfExistsUpdate)) {
					fmt.Fprintln(d.IO.ErrOut, "To change an existing localization, use `asc iap versions localizations update --localization-id LOCALIZATION_ID` with --name or --description.")
				}
				return err
			}
			if err := shared.ValidateProductLocalizationDescription(d, *description); err != nil {
				return err
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap versions localizations create: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			attrs := asc.InAppPurchaseLocalizationV2CreateAttributes{Name: nameValue, Locale: localeValue}
			typedDescription := ""
			if descriptionValue := strings.TrimSpace(*description); descriptionValue != "" {
				attrs.Description = &asc.NullableString{Value: &descriptionValue}
				typedDescription = d.TypedFlagValue(fs.Lookup("description"))
			}
			resp, err := client.CreateInAppPurchaseLocalizationV2(requestCtx, vid, attrs)
			if err != nil {
				existingID, _, resolveErr := shared.ResolveIfExistsConflict(ifExistsMode, err, iapLocalizationCreateExistsCodes, func() (string, bool, error) {
					return findIAPVersionLocalization(requestCtx, client, vid, localeValue)
				})
				if resolveErr != nil {
					rerun := ""
					if ifExistsMode == shared.IfExistsFail && shared.IsIfExistsConflict(resolveErr, iapLocalizationCreateExistsCodes) {
						rerun = d.IfExistsSkipRerun("asc iap versions localizations create", fs)
					}
					return withIAPVersionLocalizationExistsHint(requestCtx, client, vid, localeValue, d.TypedFlagValue(fs.Lookup("name")), typedDescription, fmt.Errorf("iap versions localizations create: failed to create: %w", resolveErr), rerun)
				}
				if resp, err = client.GetInAppPurchaseLocalizationV2(requestCtx, existingID); err != nil {
					return fmt.Errorf("iap versions localizations create: read existing localization %s: %w", existingID, err)
				}
				fmt.Fprintf(d.IO.ErrOut, "iap versions localizations create: locale %s already exists on version %s as %s; left unchanged (--if-exists %s)\n", localeValue, vid, existingID, ifExistsMode)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newIAPVersionLocalizationsViewCommand(d *shared.Deps) *ffcli.Command {
	var includes, localizationFieldValues, versionFieldValues []string

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		FlagSetName: "versions localizations view",
		Name:        "view",
		ShortUsage:  `asc iap versions localizations view --localization-id "LOCALIZATION_ID"`,
		ShortHelp:   "View a version-scoped IAP localization.",
		LongHelp:    "View a version-scoped IAP localization.",
		IDFlag:      "localization-id",
		IDUsage:     "Localization ID",
		IDType:      "inAppPurchaseLocalizations",
		Deps:        d,
		Flags: func(fs *flag.FlagSet) func() error {
			include := fs.String("include", "", "Include relationship: version")
			localizationFields := fs.String("localization-fields", "", "fields[inAppPurchaseLocalizations] (comma-separated)")
			versionFields := fs.String("version-fields", "", "fields[inAppPurchaseVersions] (comma-separated)")
			return func() (err error) {
				includes, err = shared.NormalizeSelection(*include, []string{"version"}, "--include")
				if err != nil {
					return d.UsageErr(fmt.Errorf("iap versions localizations view: %w", err))
				}
				localizationFieldValues, err = shared.NormalizeSelection(*localizationFields, iapVersionLocalizationFields, "--localization-fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("iap versions localizations view: %w", err))
				}
				versionFieldValues, err = shared.NormalizeSelection(*versionFields, iapVersionFields, "--version-fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("iap versions localizations view: %w", err))
				}
				return nil
			}
		},
		NotFoundHint: "List the version's localizations with asc iap versions localizations list --version-id VERSION_ID --paginate --output json and use a data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetInAppPurchaseLocalizationV2(
				ctx, id,
				asc.WithIAPLocalizationV2Include(includes),
				asc.WithIAPLocalizationV2Fields(localizationFieldValues),
				asc.WithIAPLocalizationV2VersionFields(versionFieldValues),
			)
		},
	})
}

func newIAPVersionLocalizationsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions localizations update", flag.ExitOnError)
	id := shared.BindResourceIDFlag(fs, "localization-id", "inAppPurchaseLocalizations", "Localization ID")
	shared.BindFlagAlias(fs, "id", "localization-id")
	name := fs.String("name", "", "Localization name")
	clearName := fs.Bool("clear-name", false, "Clear the localization name")
	description := fs.String("description", "", fmt.Sprintf("Description (at most %d characters)", shared.ProductLocalizationDescriptionMaxLength))
	clearDescription := fs.Bool("clear-description", false, "Clear the description")
	shared.AllowBlankFlags(fs, "name", "description")
	output := d.BindOutputFlags(fs)
	shared.SetCommandConstraints(fs, shared.ProductLocalizationDescriptionConstraints)
	return &ffcli.Command{
		Name: "update", ShortUsage: `asc iap versions localizations update --localization-id "LOCALIZATION_ID" [flags]`, ShortHelp: "Update a version-scoped IAP localization.", LongHelp: "Update a version-scoped IAP localization.\n\nExamples:\n  asc iap versions localizations update --localization-id \"LOCALIZATION_ID\" --name \"New Name\"\n  asc iap versions localizations update --localization-id \"LOCALIZATION_ID\" --clear-description", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			value := strings.TrimSpace(*id)
			if value == "" {
				return d.RequiredFlag("--localization-id")
			}
			nameSet, descriptionSet := shared.FlagProvided(fs, "name"), shared.FlagProvided(fs, "description")
			if nameSet && *clearName {
				return d.InvalidUsageError("iap versions localizations update: --name and --clear-name are mutually exclusive")
			}
			if descriptionSet && *clearDescription {
				return d.InvalidUsageError("iap versions localizations update: --description and --clear-description are mutually exclusive")
			}
			if !nameSet && !descriptionSet && !*clearName && !*clearDescription {
				return d.UpdateFlagRequired(fs, name, clearName, description, clearDescription)
			}
			if err := shared.ValidateProductLocalizationDescription(d, *description); err != nil {
				return err
			}
			attrs := asc.InAppPurchaseLocalizationUpdateAttributes{}
			if nameSet {
				nameValue := strings.TrimSpace(*name)
				attrs.Name = &asc.NullableString{Value: &nameValue}
			} else if *clearName {
				attrs.Name = &asc.NullableString{}
			}
			if descriptionSet {
				descriptionValue := strings.TrimSpace(*description)
				attrs.Description = &asc.NullableString{Value: &descriptionValue}
			} else if *clearDescription {
				attrs.Description = &asc.NullableString{}
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap versions localizations update: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.UpdateInAppPurchaseLocalizationV2(requestCtx, value, attrs)
			if err != nil {
				return fmt.Errorf("iap versions localizations update: failed to update: %w", err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func newIAPVersionLocalizationsDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		FlagSetName: "versions localizations delete",
		Name:        "delete",
		ShortUsage:  `asc iap versions localizations delete --localization-id "LOCALIZATION_ID" --confirm`,
		ShortHelp:   "Delete a version-scoped IAP localization.",
		LongHelp:    "Delete a version-scoped IAP localization.",
		IDFlag:      "localization-id",
		IDUsage:     "Localization ID",
		IDType:      "inAppPurchaseLocalizations",
		Deps:        d,
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteInAppPurchaseLocalizationV2(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
}

// withIAPVersionLocalizationExistsHint names the update command when a 409 on
// create meets a locale the version already has. The read is best effort; when
// it fails or finds no such locale, createErr is returned unchanged.
// name and description are the values as the caller typed them; description is
// empty when create sent none.
// A non-empty skipRerun is appended as the rerun that keeps it unchanged.
func withIAPVersionLocalizationExistsHint(ctx context.Context, client *asc.Client, versionID, locale, name, description string, createErr error, skipRerun string) error {
	if !errors.Is(createErr, asc.ErrConflict) {
		return createErr
	}
	// A version that left its editable state rejects the update too, so only
	// the rerun that keeps the locale unchanged is worth a read-back.
	unmodifiable := shared.IsIfExistsConflict(createErr, []string{"STATE_ERROR.IAP_VERSION_UNMODIFIABLE"})
	if unmodifiable && skipRerun == "" {
		return createErr
	}
	localizations, err := client.GetInAppPurchaseVersionLocalizations(ctx, versionID, asc.Limit[asc.IAPVersionLocalizationsOption](200))
	if err != nil {
		return createErr
	}
	for _, localization := range localizations.Data {
		if !strings.EqualFold(strings.TrimSpace(localization.Attributes.Locale), locale) {
			continue
		}
		if unmodifiable {
			const newVersion = "asc iap versions create --iap-id IAP_ID"
			return shared.WithRecoveryHints(shared.WithDiagnostic(createErr, shared.DiagnosticResourceConflict, "--locale"), fmt.Sprintf("Version %s already has localization %s for %s and can no longer be edited. To keep it unchanged and exit 0, rerun with `%s`. To change it, create a new version with `%s`.", versionID, localization.ID, locale, skipRerun, newVersion), "The locale already exists on this version, which can no longer be edited. To keep it unchanged and exit 0, rerun the same command with --if-exists skip. To change it, create a new version with "+newVersion+".")
		}
		update := fmt.Sprintf("asc iap versions localizations update --localization-id %s --name %s", localization.ID, shellQuotedRemediationArgument(name, "NAME"))
		if description != "" {
			update += " --description " + shellQuotedRemediationArgument(description, "DESCRIPTION")
		}
		hint := fmt.Sprintf("Version %s already has localization %s for %s. Change it with `%s`.", versionID, localization.ID, locale, update)
		if skipRerun != "" {
			hint += fmt.Sprintf(" To keep it unchanged and exit 0, rerun with `%s`.", skipRerun)
		}
		var recovery shared.JSONHint = "The locale already exists on this version. Find its ID with asc iap versions localizations list --version-id VERSION_ID and change it with asc iap versions localizations update --localization-id LOCALIZATION_ID."
		if skipRerun != "" {
			recovery += " To keep it unchanged and exit 0, rerun the same command with --if-exists skip."
		}
		return shared.WithRecoveryHints(shared.WithDiagnostic(createErr, shared.DiagnosticResourceConflict, "--locale"), hint, recovery)
	}
	return createErr
}

// iapLocalizationCreateExistsCodes lists the Apple 409 code for a locale the
// IAP version already has, verified live against app 6759231657 on 2026-12-02.
var iapLocalizationCreateExistsCodes = []string{"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE"}

func findIAPVersionLocalization(ctx context.Context, client *asc.Client, versionID, locale string) (string, bool, error) {
	localizations, err := client.GetInAppPurchaseVersionLocalizations(ctx, versionID, asc.Limit[asc.IAPVersionLocalizationsOption](200))
	if err != nil {
		return "", false, err
	}
	for _, localization := range localizations.Data {
		if strings.EqualFold(strings.TrimSpace(localization.Attributes.Locale), locale) && localization.ID != "" {
			return localization.ID, true, nil
		}
	}
	return "", false, nil
}

func resolveNewestIAPVersionID(ctx context.Context, d *shared.Deps, client *asc.Client, appValue, selector string) (string, error) {
	iapID, err := resolveIAPReadIDWithTimeout(ctx, d, client, appValue, selector)
	if err != nil {
		return "", err
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	newestID, err := newestIAPVersionID(requestCtx, client, iapID)
	if err != nil {
		return "", fmt.Errorf("failed to fetch versions: %w", err)
	}
	if newestID == "" {
		return "", shared.WithDiagnostic(fmt.Errorf("in-app purchase %s has no versions; create one with: asc iap versions create %s--iap-id %q", iapID, iapAppArg(d.ResolveAppSelector(appValue).SuggestedWriteApp(selector)), iapID), shared.DiagnosticResourceNotFound, "--iap-id")
	}
	return newestID, nil
}

// newestIAPVersionID returns the version with the highest number, or "" when
// the in-app purchase has none.
func newestIAPVersionID(ctx context.Context, client *asc.Client, iapID string) (string, error) {
	resp, err := client.GetInAppPurchaseVersions(ctx, iapID, asc.Limit[asc.IAPVersionsOption](200))
	if err != nil {
		return "", err
	}
	aggregated, err := asc.PaginateAll(ctx, resp, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetInAppPurchaseVersions(pageCtx, iapID, asc.WithIAPVersionsNextURL(nextURL))
	})
	if err != nil {
		return "", err
	}
	newestID, newest := "", -1
	for _, version := range aggregated.(*asc.InAppPurchaseVersionsResponse).Data {
		if id := strings.TrimSpace(version.ID); id != "" && version.Attributes.Version > newest {
			newestID, newest = id, version.Attributes.Version
		}
	}
	return newestID, nil
}
