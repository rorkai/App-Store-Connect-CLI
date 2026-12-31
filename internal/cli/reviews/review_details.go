package reviews

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const (
	reviewDetailDemoAccountNameUsage     = "Demo account name when demo credentials are required"
	reviewDetailDemoAccountPasswordUsage = "Demo account password when demo credentials are required; 100 characters or fewer"
	reviewDetailDemoAccountRequiredUsage = "Set true only when App Review needs demo credentials; leave false when reviewer guidance in --notes is enough"
	reviewDetailNotesUsage               = "Review notes for reviewer instructions or context; supplemental when demo credentials are required; at most 4,000 characters"
	reviewDetailContactPhoneUsage        = "Contact phone with a plus sign and country code, for example +1 408 555 0100"
	reviewDetailDemoCredentialsError     = "Error: --demo-account-required=true requires both --demo-account-name and --demo-account-password"
	reviewDetailDemoPasswordLengthError  = "Error: --demo-account-password must be 100 characters or fewer"
	reviewDetailDemoPasswordMaxLength    = 100
)

// reviewDetailsReadContext refuses redirected reads when a selector was given
// to check the detail against, so another resource cannot stand in for it.
func reviewDetailsReadContext(ctx context.Context, appSelector shared.AppSelector, detailID, versionID string) context.Context {
	if strings.TrimSpace(appSelector.Value) == "" && (detailID == "" || versionID == "") {
		return ctx
	}
	return asc.WithNoRedirectReads(ctx)
}

func newReviewDetailsGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("details-get", flag.ExitOnError)

	detailID := shared.BindResourceIDFlag(fs, "id", "appStoreReviewDetails", "App Store review detail ID")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID: get that version's review detail")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact name: get the review detail of its editable (else live) version, or require --id or --version-id to be this app's")
	platform := fs.String("platform", "", "Platform of the version --app picks when the app has several: IOS, MAC_OS, TV_OS, VISION_OS")
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "details-get",
		ShortUsage: "asc review details-get --id \"DETAIL_ID\" | --version-id \"VERSION_ID\" | --app \"APP_ID\"",
		ShortHelp:  "Get an App Store review detail by ID, version, or app.",
		LongHelp: `Get an App Store review detail by ID, by its App Store version, or for an
app's editable version (its live version when none is editable).

With --app, the --id or --version-id must belong to that app; ASC_APP_ID and
saved config do not limit them. --id with --version-id is accepted when the
detail belongs to that version.

Examples:
  asc review details-get --id "DETAIL_ID"
  asc review details-get --version-id "VERSION_ID"
  asc review details-get --app "APP_ID"
  asc review details-get --app "APP_ID" --version-id "VERSION_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			detailValue := strings.TrimSpace(*detailID)
			versionValue := strings.TrimSpace(*versionID)
			explicitAppValue := strings.TrimSpace(*appID)
			appSelector := d.ResolveAppSelector(explicitAppValue).ForRead(detailValue, versionValue)
			appValue := appSelector.Value
			platformValue := strings.TrimSpace(*platform)
			if detailValue == "" && versionValue == "" && explicitAppValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id, --version-id, or --app is required")
				return shared.MissingRequiredUsageError("--id")
			}
			if platformValue != "" {
				if explicitAppValue == "" || versionValue != "" || detailValue != "" {
					return shared.WithDiagnostic(d.UsageError("--platform picks the version for --app; pass it with --app and without --id or --version-id"), shared.DiagnosticConflictingInput, "--platform")
				}
				normalized, err := shared.NormalizeAppStoreVersionPlatform(platformValue)
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
				}
				platformValue = normalized
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review details-get: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			requestCtx = reviewDetailsReadContext(requestCtx, d.ResolveAppSelector(explicitAppValue), detailValue, versionValue)

			if detailValue != "" {
				if err := verifyReviewDetailsDetailOwner(requestCtx, client, appSelector, detailValue, versionValue, "review details-get"); err != nil {
					return err
				}
				resp, err := client.GetAppStoreReviewDetail(requestCtx, detailValue)
				if err != nil {
					return fmt.Errorf("review details-get: failed to fetch: %w", err)
				}

				shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
				return d.PrintOutput(presentableReviewDetail(resp, *includeSensitive), *output.Output, *output.Pretty)
			}

			if appValue != "" {
				resolvedAppID, err := shared.ResolveScopedAppID(requestCtx, client, appSelector)
				if err != nil {
					return fmt.Errorf("review details-get: %w", err)
				}
				if versionValue != "" {
					if _, err := shared.ResolveOwnedAppStoreVersionByID(requestCtx, client, resolvedAppID, versionValue, ""); err != nil {
						err = shared.WithAppStoreVersionIDRecovery(err)
						return fmt.Errorf("review details-get: %w", err)
					}
				} else {
					selected, err := shared.ResolveDefaultAppStoreVersion(requestCtx, client, resolvedAppID, platformValue)
					if err != nil {
						return fmt.Errorf("review details-get: %w", err)
					}
					fmt.Fprintln(d.IO.ErrOut, selected.Note("--version-id"))
					return printReviewDetailForVersion(requestCtx, d, client, "review details-get", selected.ID, *includeSensitive, output)
				}
			}

			err = printReviewDetailForVersion(requestCtx, d, client, "review details-get", versionValue, *includeSensitive, output)
			return shared.WithAppStoreVersionIDRecovery(err)
		},
	}
}

func newReviewDetailsForVersionCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("details-for-version", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (required)")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact name: require --version-id to be this app's")
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "details-for-version",
		ShortUsage: "asc review details-for-version --version-id \"VERSION_ID\"",
		ShortHelp:  "Get the review detail for a version.",
		LongHelp: `Get the review detail for a specific App Store version.

With --app, the version must belong to that app; ASC_APP_ID and saved config do
not limit it.

Examples:
  asc review details-for-version --version-id "VERSION_ID"
  asc review details-for-version --app "APP_ID" --version-id "VERSION_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			versionValue := strings.TrimSpace(*versionID)
			if versionValue == "" {
				return d.RequiredFlag("--version-id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review details-for-version: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			appSelector := d.ResolveAppSelector(*appID)
			requestCtx = reviewDetailsReadContext(requestCtx, appSelector, "", versionValue)
			appSelector = appSelector.ForRead(versionValue)

			if err := verifyReviewDetailsVersionOwner(requestCtx, client, appSelector, versionValue, "review details-for-version"); err != nil {
				return err
			}

			err = printReviewDetailForVersion(requestCtx, d, client, "review details-for-version", versionValue, *includeSensitive, output)
			return shared.WithAppStoreVersionIDRecovery(err)
		},
	}
}

// printReviewDetailForVersion prints the review detail of versionID, or the
// not-configured state when the version exists without one.
func printReviewDetailForVersion(ctx context.Context, d *shared.Deps, client *asc.Client, command, versionValue string, includeSensitive bool, output shared.OutputFlags) error {
	resp, err := client.GetAppStoreReviewDetailForVersion(ctx, versionValue)
	if err != nil {
		if asc.IsNotFound(err) {
			if _, versionErr := client.GetAppStoreVersion(ctx, versionValue); versionErr != nil {
				return fmt.Errorf("%s: failed to fetch: %w", command, versionErr)
			}
			message := reviewDetailNotConfiguredMessage(versionValue)
			warnNotConfigured(d, message)
			result := reviewDetailNotConfiguredResult{
				VersionID:  versionValue,
				Configured: false,
				Message:    message,
			}
			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error {
					renderNotConfiguredState(d, "Review Detail", "versionId", versionValue, message, false)
					return nil
				},
				func() error {
					renderNotConfiguredState(d, "Review Detail", "versionId", versionValue, message, true)
					return nil
				},
			)
		}
		return fmt.Errorf("%s: failed to fetch: %w", command, err)
	}

	shared.WarnIncludeSensitive(d.IO.ErrOut, includeSensitive)
	return d.PrintOutput(presentableReviewDetail(resp, includeSensitive), *output.Output, *output.Pretty)
}

func verifyReviewDetailsVersionOwner(ctx context.Context, client *asc.Client, appSelector shared.AppSelector, versionValue, command string) error {
	if appSelector.Value == "" {
		return nil
	}
	resolvedAppID, err := shared.ResolveScopedAppID(ctx, client, appSelector)
	if err != nil {
		return fmt.Errorf("%s: %w", command, err)
	}
	if _, err := shared.ResolveOwnedAppStoreVersionByID(ctx, client, resolvedAppID, versionValue, ""); err != nil {
		if appSelector.Source == shared.AppSelectorFromConfiguration {
			if diagnostic, ok := shared.DiagnosticFromError(err); ok && diagnostic.Parameter == "--version-id" {
				err = fmt.Errorf("%w. For an intentional standalone ID, set ASC_APP_ID=", err)
				err = shared.WithDiagnostic(err, diagnostic.Code, diagnostic.Parameter)
			}
		}
		err = shared.WithAppStoreVersionIDRecovery(err)
		return fmt.Errorf("%s: %w", command, err)
	}
	return nil
}

// verifyReviewDetailsDetailOwner requires detailID to belong to wantVersionID
// and to the selected app, when given.
func verifyReviewDetailsDetailOwner(ctx context.Context, client *asc.Client, appSelector shared.AppSelector, detailID, wantVersionID, command string) error {
	if appSelector.Value == "" && wantVersionID == "" {
		return nil
	}
	detailFlag := "--id"
	if strings.HasPrefix(command, "review attachments-") {
		detailFlag = "--review-detail"
	}
	resolvedAppID := ""
	if appSelector.Value != "" {
		var err error
		if resolvedAppID, err = shared.ResolveScopedAppID(ctx, client, appSelector); err != nil {
			return fmt.Errorf("%s: %w", command, err)
		}
	}
	resp, err := client.GetAppStoreReviewDetailForOwnership(ctx, detailID)
	if err != nil {
		return fmt.Errorf("%s: failed to verify review detail ownership: %w", command, err)
	}
	if resp == nil {
		return fmt.Errorf("%s: review detail ownership response was empty", command)
	}
	if resp.Data.Type != asc.ResourceTypeAppStoreReviewDetails {
		return fmt.Errorf("%s: expected review detail resource type %q, got %q", command, asc.ResourceTypeAppStoreReviewDetails, resp.Data.Type)
	}
	if resp.Data.ID != strings.TrimSpace(detailID) {
		return fmt.Errorf("%s: expected review detail %q, got %q", command, strings.TrimSpace(detailID), resp.Data.ID)
	}
	versionID, err := reviewDetailVersionID(resp.Data.Relationships)
	if err != nil {
		return fmt.Errorf("%s: %w", command, err)
	}
	if wantVersionID != "" && versionID != wantVersionID {
		mismatch := shared.NewValidationError(fmt.Errorf("review detail %q belongs to version %q, not %q; the two must belong together", detailID, versionID, wantVersionID))
		return fmt.Errorf("%s: %w", command, shared.WithDiagnostic(mismatch, shared.DiagnosticInvalidInput, detailFlag))
	}
	if resolvedAppID == "" {
		return nil
	}
	if _, err := shared.ResolveOwnedAppStoreVersionByID(ctx, client, resolvedAppID, versionID, ""); err != nil {
		if diagnostic, ok := shared.DiagnosticFromError(err); ok && diagnostic.Parameter == "--version-id" {
			err = fmt.Errorf("verify review detail %q: %w", detailID, err)
			if appSelector.Source == shared.AppSelectorFromConfiguration {
				err = fmt.Errorf("%w. For an intentional standalone ID, set ASC_APP_ID=", err)
			}
			err = shared.WithDiagnostic(err, diagnostic.Code, detailFlag)
		}
		return fmt.Errorf("%s: %w", command, err)
	}
	return nil
}

func reviewDetailVersionID(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("review detail appStoreVersion relationship is missing")
	}
	var relationships struct {
		AppStoreVersion struct {
			Data asc.ResourceData `json:"data"`
		} `json:"appStoreVersion"`
	}
	if err := json.Unmarshal(raw, &relationships); err != nil {
		return "", fmt.Errorf("review detail appStoreVersion relationship is invalid: %w", err)
	}
	if relationships.AppStoreVersion.Data.Type != asc.ResourceTypeAppStoreVersions {
		return "", fmt.Errorf("expected review detail appStoreVersion relationship type %q, got %q", asc.ResourceTypeAppStoreVersions, relationships.AppStoreVersion.Data.Type)
	}
	if strings.TrimSpace(relationships.AppStoreVersion.Data.ID) == "" {
		return "", fmt.Errorf("review detail appStoreVersion relationship ID is missing")
	}
	return strings.TrimSpace(relationships.AppStoreVersion.Data.ID), nil
}

func newReviewDetailsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("details-create", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (required)")
	contactFirstName := fs.String("contact-first-name", "", "Contact first name (required for new review details)")
	contactLastName := fs.String("contact-last-name", "", "Contact last name")
	contactEmail := fs.String("contact-email", "", "Contact email")
	contactPhone := fs.String("contact-phone", "", reviewDetailContactPhoneUsage+" (required for new review details)")
	demoAccountName := fs.String("demo-account-name", "", reviewDetailDemoAccountNameUsage)
	demoAccountPassword := fs.String("demo-account-password", "", reviewDetailDemoAccountPasswordUsage)
	demoAccountRequired := fs.Bool("demo-account-required", false, reviewDetailDemoAccountRequiredUsage)
	notes := fs.String("notes", "", reviewDetailNotesUsage)
	ifExists := shared.BindIfExistsFlag(fs, shared.IfExistsSkip, shared.IfExistsUpdate)
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	shared.AllowBlankFlags(fs, "contact-first-name", "contact-last-name", "contact-email", "contact-phone", "demo-account-name", "demo-account-password", "notes")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "details-create",
		ShortUsage: "asc review details-create --version-id \"VERSION_ID\" [flags]",
		ShortHelp:  "Create App Store review details for a version.",
		LongHelp: `Create App Store review details for a version.

When ASC_APP_ID or saved config selects an app, the version must belong to it.

New review details need ` + "`--contact-first-name`" + ` and ` + "`--contact-phone`" + `, which App
Store Connect rejects a new detail without; with ` + "`--if-exists skip`" + ` or ` + "`update`" + ` they
may come from the existing detail. ` + "`--notes`" + ` allow at most 4,000 characters, and
+1 phone numbers need 10 digits after the country code. These are checked
before any request.

Leave ` + "`--demo-account-required`" + ` false when ` + "`--notes`" + ` are enough for reviewer instructions.
Use ` + "`--demo-account-required=true`" + ` only when App Review needs demo credentials.
Do not use placeholder demo credentials just to satisfy the field shape.

Examples:
  asc review details-create --version-id "VERSION_ID" --contact-first-name "Dev" --contact-last-name "Support" --contact-email "dev@example.com" --contact-phone "+1 408 555 0100" --notes "Reviewer can use the guest flow from the welcome screen."
  asc review details-create --version-id "VERSION_ID" --contact-first-name "Dev" --contact-last-name "Support" --contact-email "dev@example.com" --contact-phone "+1 408 555 0100" --demo-account-required=true --demo-account-name "reviewer@example.com" --demo-account-password "app-specific-password" --notes "2FA is disabled for this review account."
  asc review details-create --version-id "VERSION_ID" --notes "Reviewer notes" --if-exists update

--if-exists controls what happens when App Store Connect answers 409 because
the version already has review details. fail (default) returns the error.
skip reads the existing detail back, prints it unchanged, and exits 0. update
applies the same flags to the existing detail with asc review details-update.
Any other 409 keeps failing.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			versionValue := strings.TrimSpace(*versionID)
			if versionValue == "" {
				return d.RequiredFlag("--version-id")
			}
			ifExistsMode, err := d.ParseIfExistsMode(*ifExists, shared.IfExistsSkip, shared.IfExistsUpdate)
			if err != nil {
				return err
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})

			if err := d.RejectValueReferences(fs, shared.ReviewDetailTextFlags...); err != nil {
				return err
			}
			if visited["demo-account-password"] {
				if err := validateReviewDetailDemoPasswordSecret(d, asc.DemoPasswordInput(*demoAccountPassword)); err != nil {
					return err
				}
			}
			needsExistingDemoCredentials := ifExistsMode == shared.IfExistsUpdate &&
				visited["demo-account-required"] && *demoAccountRequired &&
				(!visited["demo-account-name"] || !visited["demo-account-password"])
			if visited["demo-account-required"] && *demoAccountRequired && !needsExistingDemoCredentials {
				if err := validateReviewDetailDemoCredentialValues(d, strings.TrimSpace(*demoAccountName), asc.DemoPasswordInput(*demoAccountPassword)); err != nil {
					return err
				}
			} else if visited["demo-account-password"] {
				if err := validateReviewDetailDemoPasswordLength(d, asc.DemoPasswordInput(*demoAccountPassword)); err != nil {
					return err
				}
			}
			if err := validateReviewDetailInputValues(d, visited, strings.TrimSpace(*notes), strings.TrimSpace(*contactPhone)); err != nil {
				return err
			}
			// With --if-exists skip or update the version may already carry its
			// contact fields, so only a plain create must supply them.
			if ifExistsMode == shared.IfExistsFail {
				if err := validateReviewDetailCreateContacts(d, visited, map[string]string{
					"contact-first-name": *contactFirstName,
					"contact-phone":      *contactPhone,
				}); err != nil {
					return err
				}
			}

			var attrsPtr *asc.AppStoreReviewDetailCreateAttributes
			if hasReviewDetailUpdates(visited) {
				attrs := asc.AppStoreReviewDetailCreateAttributes{}
				if visited["contact-first-name"] {
					value := strings.TrimSpace(*contactFirstName)
					attrs.ContactFirstName = &value
				}
				if visited["contact-last-name"] {
					value := strings.TrimSpace(*contactLastName)
					attrs.ContactLastName = &value
				}
				if visited["contact-email"] {
					value := strings.TrimSpace(*contactEmail)
					attrs.ContactEmail = &value
				}
				if visited["contact-phone"] {
					value := strings.TrimSpace(*contactPhone)
					attrs.ContactPhone = &value
				}
				if visited["demo-account-name"] {
					value := strings.TrimSpace(*demoAccountName)
					attrs.DemoAccountName = &value
				}
				if visited["demo-account-password"] {
					value := asc.DemoPasswordInput(*demoAccountPassword)
					attrs.DemoAccountPassword = &value
				}
				if visited["demo-account-required"] {
					value := *demoAccountRequired
					attrs.DemoAccountRequired = &value
				}
				if visited["notes"] {
					value := strings.TrimSpace(*notes)
					attrs.Notes = &value
				}
				attrsPtr = &attrs
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review details-create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			appSelector := d.ResolveAppSelector("")
			requestCtx = reviewDetailsReadContext(requestCtx, appSelector, "", versionValue)

			if err := verifyReviewDetailsVersionOwner(requestCtx, client, appSelector, versionValue, "review details-create"); err != nil {
				return err
			}

			var resp *asc.AppStoreReviewDetailResponse
			var existing *asc.AppStoreReviewDetailResponse
			handled := false
			if needsExistingDemoCredentials {
				existing, err = client.GetAppStoreReviewDetailForVersion(requestCtx, versionValue)
				if err != nil {
					if asc.IsNotFound(err) {
						return validateReviewDetailDemoCredentialValues(d, strings.TrimSpace(*demoAccountName), asc.DemoPasswordInput(*demoAccountPassword))
					}
					return fmt.Errorf("review details-create: failed to read existing review details for demo credential validation: %w", err)
				}
				if strings.TrimSpace(existing.Data.ID) == "" {
					return fmt.Errorf("review details-create: existing review detail response did not include an id")
				}

				if err := validateReviewDetailDemoCredentialsWithExisting(d,
					existing.Data.Attributes,
					visited,
					strings.TrimSpace(*demoAccountName),
					asc.DemoPasswordInput(*demoAccountPassword),
				); err != nil {
					return err
				}
				handled = true
			} else {
				resp, err = client.CreateAppStoreReviewDetail(requestCtx, versionValue, reviewDetailCreateAttributes(attrsPtr))
			}
			if err != nil {
				var resolveErr error
				existing, handled, resolveErr = shared.ResolveIfExistsConflict(ifExistsMode, err, reviewDetailsCreateExistsCodes, func() (*asc.AppStoreReviewDetailResponse, bool, error) {
					detail, lookupErr := client.GetAppStoreReviewDetailForVersion(requestCtx, versionValue)
					if asc.IsNotFound(lookupErr) {
						return nil, false, nil
					}
					if lookupErr != nil {
						return nil, false, lookupErr
					}
					return detail, strings.TrimSpace(detail.Data.ID) != "", nil
				})
				if resolveErr != nil {
					return withReviewDetailExistsHint(ifExistsMode, fmt.Errorf("review details-create: failed to create: %w", resolveErr))
				}
				if !handled {
					return fmt.Errorf("review details-create: failed to create: %w", err)
				}
			}
			if handled {
				resp = existing
				outcome := "left unchanged"
				if ifExistsMode == shared.IfExistsUpdate && attrsPtr != nil {
					updated, updateErr := client.UpdateAppStoreReviewDetail(requestCtx, existing.Data.ID, reviewDetailUpdateAttributesFromCreate(*attrsPtr))
					if updateErr != nil {
						return fmt.Errorf("review details-create: update existing review detail %s: %w", existing.Data.ID, updateErr)
					}
					resp = updated
					outcome = "updated it in place"
				}
				fmt.Fprintf(d.IO.ErrOut, "review details-create: review detail %s already exists for version %s; %s (--if-exists %s)\n", existing.Data.ID, versionValue, outcome, ifExistsMode)
			}

			shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
			return d.PrintOutput(presentableReviewDetail(resp, *includeSensitive), *output.Output, *output.Pretty)
		},
	}
}

func newReviewDetailsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("details-update", flag.ExitOnError)

	detailID := shared.BindResourceIDFlag(fs, "id", "appStoreReviewDetails", "App Store review detail ID")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID: update that version's review detail")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact name: require --id or --version-id to be this app's")
	contactFirstName := fs.String("contact-first-name", "", "Contact first name")
	contactLastName := fs.String("contact-last-name", "", "Contact last name")
	contactEmail := fs.String("contact-email", "", "Contact email")
	contactPhone := fs.String("contact-phone", "", reviewDetailContactPhoneUsage)
	demoAccountName := fs.String("demo-account-name", "", reviewDetailDemoAccountNameUsage)
	demoAccountPassword := fs.String("demo-account-password", "", reviewDetailDemoAccountPasswordUsage)
	demoAccountRequired := fs.Bool("demo-account-required", false, reviewDetailDemoAccountRequiredUsage)
	notes := fs.String("notes", "", reviewDetailNotesUsage)
	includeSensitive := shared.BindIncludeSensitiveFlag(fs)
	shared.AllowBlankFlags(fs, "contact-first-name", "contact-last-name", "contact-email", "contact-phone", "demo-account-name", "demo-account-password", "notes")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "details-update",
		ShortUsage: "asc review details-update --id \"DETAIL_ID\" | --version-id \"VERSION_ID\" [flags]",
		ShortHelp:  "Update App Store review details.",
		LongHelp: `Update App Store review details.

When --app, ASC_APP_ID, or saved config selects an app, the detail or version
must belong to it. For a standalone --id, set ASC_APP_ID= and omit --app.
--id with --version-id is accepted when the detail belongs to that version.

` + "`--notes`" + ` allow at most 4,000 characters, and +1 phone numbers need 10 digits
after the country code. These are checked before any request.

Leave ` + "`--demo-account-required`" + ` false when ` + "`--notes`" + ` are enough for reviewer instructions.
Use ` + "`--demo-account-required=true`" + ` only when App Review needs demo credentials.
Do not use placeholder demo credentials just to satisfy the field shape.

Examples:
  asc review details-update --id "DETAIL_ID" --notes "Reviewer can use the guest flow from the welcome screen."
  asc review details-update --version-id "VERSION_ID" --notes "Reviewer can use the guest flow from the welcome screen."
  asc review details-update --id "DETAIL_ID" --demo-account-required=true --demo-account-name "reviewer@example.com" --demo-account-password "rotated-password" --notes "This account has full reviewer access."`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			detailValue := strings.TrimSpace(*detailID)
			versionValue := strings.TrimSpace(*versionID)
			explicitAppValue := strings.TrimSpace(*appID)
			if detailValue == "" && versionValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id or --version-id is required")
				return shared.MissingRequiredUsageError("--id")
			}
			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})

			if !hasReviewDetailUpdates(visited) {
				return d.UpdateFlagRequired(fs, contactFirstName, contactLastName, contactEmail, contactPhone, demoAccountName, demoAccountPassword, demoAccountRequired, notes)
			}
			if err := d.RejectValueReferences(fs, shared.ReviewDetailTextFlags...); err != nil {
				return err
			}
			if visited["demo-account-password"] {
				if err := validateReviewDetailDemoPasswordSecret(d, asc.DemoPasswordInput(*demoAccountPassword)); err != nil {
					return err
				}
				if err := validateReviewDetailDemoPasswordLength(d, asc.DemoPasswordInput(*demoAccountPassword)); err != nil {
					return err
				}
			}
			if err := validateReviewDetailInputValues(d, visited, strings.TrimSpace(*notes), strings.TrimSpace(*contactPhone)); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review details-update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			appSelector := d.ResolveAppSelector(explicitAppValue)
			requestCtx = reviewDetailsReadContext(requestCtx, appSelector, detailValue, versionValue)

			var existing *asc.AppStoreReviewDetailResponse
			if detailValue != "" {
				if err := verifyReviewDetailsDetailOwner(requestCtx, client, appSelector, detailValue, versionValue, "review details-update"); err != nil {
					return err
				}
			} else {
				if err := verifyReviewDetailsVersionOwner(requestCtx, client, appSelector, versionValue, "review details-update"); err != nil {
					return err
				}
				existing, err = client.GetAppStoreReviewDetailForVersion(requestCtx, versionValue)
				if err != nil && !asc.IsNotFound(err) {
					return fmt.Errorf("review details-update: failed to fetch review detail for version: %w", err)
				}
				if err != nil || existing == nil || strings.TrimSpace(existing.Data.ID) == "" {
					return fmt.Errorf("review details-update: no review detail found for version %q: %w", versionValue, asc.ErrNotFound)
				}
				detailValue = strings.TrimSpace(existing.Data.ID)
			}

			if err := validateReviewDetailUpdateDemoCredentials(d,
				requestCtx,
				client,
				detailValue,
				existing,
				visited,
				*demoAccountRequired,
				strings.TrimSpace(*demoAccountName),
				asc.DemoPasswordInput(*demoAccountPassword),
			); err != nil {
				return err
			}

			attrs := asc.AppStoreReviewDetailUpdateAttributes{}
			if visited["contact-first-name"] {
				value := strings.TrimSpace(*contactFirstName)
				attrs.ContactFirstName = &value
			}
			if visited["contact-last-name"] {
				value := strings.TrimSpace(*contactLastName)
				attrs.ContactLastName = &value
			}
			if visited["contact-email"] {
				value := strings.TrimSpace(*contactEmail)
				attrs.ContactEmail = &value
			}
			if visited["contact-phone"] {
				value := strings.TrimSpace(*contactPhone)
				attrs.ContactPhone = &value
			}
			if visited["demo-account-name"] {
				value := strings.TrimSpace(*demoAccountName)
				attrs.DemoAccountName = &value
			}
			if visited["demo-account-password"] {
				value := asc.DemoPasswordInput(*demoAccountPassword)
				attrs.DemoAccountPassword = &value
			}
			if visited["demo-account-required"] {
				value := *demoAccountRequired
				attrs.DemoAccountRequired = &value
			}
			if visited["notes"] {
				value := strings.TrimSpace(*notes)
				attrs.Notes = &value
			}

			resp, err := client.UpdateAppStoreReviewDetail(requestCtx, detailValue, attrs)
			if err != nil {
				return fmt.Errorf("review details-update: failed to update: %w", err)
			}

			shared.WarnIncludeSensitive(d.IO.ErrOut, *includeSensitive)
			return d.PrintOutput(presentableReviewDetail(resp, *includeSensitive), *output.Output, *output.Pretty)
		},
	}
}

// withReviewDetailExistsHint names the one-flag retry when the version already
// has review details and the caller left --if-exists at fail: the create flags
// can be applied to the existing detail instead.
func withReviewDetailExistsHint(mode shared.IfExistsMode, err error) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if mode != shared.IfExistsFail || !ok || apiErr.StatusCode != http.StatusConflict ||
		(apiErr.Code != "STATE_ERROR.ALREADY_EXISTS" && !strings.Contains(apiErr.Detail, "already has an existing review")) {
		return err
	}
	const hint = "This version already has review details. Rerun the same command with --if-exists update to apply these flags to them, or --if-exists skip to keep them as they are."
	return shared.WithRecoveryHints(err, hint, hint)
}

// reviewDetailsCreateExistsCodes lists the Apple 409 codes accepted as "an
// appStoreReviewDetail already exists for this appStoreVersion" on
// POST /v1/appStoreReviewDetails. Live against app 6759231657 on 2026-09-15
// Apple answers this conflict with STATE_ERROR.ALREADY_EXISTS ("Resource
// already exists." / "The given app version already has an existing review.");
// the relationship and duplicate-attribute codes are kept because the version
// owns at most one detail and Apple has reported the same conflict through
// them. The read-back of GET /v1/appStoreVersions/{id}/appStoreReviewDetail is
// what finally proves existence; every other STATE_ERROR.* keeps failing.
var reviewDetailsCreateExistsCodes = []string{
	"STATE_ERROR.ALREADY_EXISTS",
	"ENTITY_ERROR.RELATIONSHIP.INVALID",
	"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE",
	"ENTITY_ERROR.ATTRIBUTE.INVALID.ALREADY_EXISTS",
}

// reviewDetailUpdateAttributesFromCreate carries the create flags over to the
// PATCH schema, which accepts the same attribute set.
func reviewDetailUpdateAttributesFromCreate(attrs asc.AppStoreReviewDetailCreateAttributes) asc.AppStoreReviewDetailUpdateAttributes {
	return asc.AppStoreReviewDetailUpdateAttributes(attrs)
}

// presentableReviewDetail withholds the demo account password unless the caller
// opted in for this invocation. The fetched response keeps its real value so
// validation and request construction stay unaffected.
func presentableReviewDetail(resp *asc.AppStoreReviewDetailResponse, includeSensitive bool) *asc.AppStoreReviewDetailResponse {
	if includeSensitive {
		return resp
	}
	return asc.RedactAppStoreReviewDetailResponse(resp)
}

func hasReviewDetailUpdates(visited map[string]bool) bool {
	return visited["contact-first-name"] ||
		visited["contact-last-name"] ||
		visited["contact-email"] ||
		visited["contact-phone"] ||
		visited["demo-account-name"] ||
		visited["demo-account-password"] ||
		visited["demo-account-required"] ||
		visited["notes"]
}

func validateReviewDetailUpdateDemoCredentials(d *shared.Deps,
	ctx context.Context,
	client *asc.Client,
	detailID string,
	existing *asc.AppStoreReviewDetailResponse,
	visited map[string]bool,
	demoAccountRequired bool,
	demoAccountName string,
	demoAccountPassword string,
) error {
	if !visited["demo-account-required"] || !demoAccountRequired {
		return nil
	}

	if visited["demo-account-name"] && visited["demo-account-password"] {
		return validateReviewDetailDemoCredentialValues(d, demoAccountName, demoAccountPassword)
	}

	resp := existing
	if resp == nil {
		var err error
		resp, err = client.GetAppStoreReviewDetail(ctx, detailID)
		if err != nil {
			return fmt.Errorf("review details-update: failed to fetch existing review details for demo credential validation: %w", err)
		}
	}

	return validateReviewDetailDemoCredentialsWithExisting(d, resp.Data.Attributes, visited, demoAccountName, demoAccountPassword)
}

func validateReviewDetailDemoCredentialsWithExisting(d *shared.Deps,
	existing asc.AppStoreReviewDetailAttributes,
	visited map[string]bool,
	demoAccountName string,
	demoAccountPassword string,
) error {
	effectiveName := demoAccountName
	if !visited["demo-account-name"] {
		effectiveName = strings.TrimSpace(existing.DemoAccountName)
	}
	effectivePassword := demoAccountPassword
	if !visited["demo-account-password"] {
		effectivePassword = strings.TrimSpace(existing.DemoAccountPassword)
	}
	return validateReviewDetailDemoCredentialValues(d, effectiveName, effectivePassword)
}

func validateReviewDetailDemoCredentialValues(d *shared.Deps, demoAccountName, demoAccountPassword string) error {
	if strings.TrimSpace(demoAccountName) == "" || strings.TrimSpace(demoAccountPassword) == "" {
		fmt.Fprintln(d.IO.ErrOut, reviewDetailDemoCredentialsError)
		return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticRequiredInputMissing, "")
	}

	return validateReviewDetailDemoPasswordLength(d, demoAccountPassword)
}

func validateReviewDetailDemoPasswordSecret(d *shared.Deps, demoAccountPassword string) error {
	if err := asc.ValidateSecretMutationValue(&demoAccountPassword); err != nil {
		return reportReviewDetailUsageError(d, shared.UsageErrorInvalidValue, shared.DiagnosticInvalidInput, "--demo-account-password", err.Error())
	}
	return nil
}

func validateReviewDetailDemoPasswordLength(d *shared.Deps, demoAccountPassword string) error {
	if utf8.RuneCountInString(demoAccountPassword) <= reviewDetailDemoPasswordMaxLength {
		return nil
	}

	fmt.Fprintln(d.IO.ErrOut, reviewDetailDemoPasswordLengthError)
	return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticInvalidInput, "--demo-account-password")
}

// reviewDetailCreateContactFlags lists the contact flags App Store Connect was
// observed rejecting a new review detail without. Last name and email are left
// to App Store Connect.
var reviewDetailCreateContactFlags = []string{
	"contact-first-name",
	"contact-phone",
}

// validateReviewDetailInputValues checks the notes and contact phone the
// command is about to send. App Store Connect otherwise rejects them only after
// the request, without saying by how much the notes are over the limit.
func validateReviewDetailInputValues(d *shared.Deps, visited map[string]bool, notes, contactPhone string) error {
	if visited["notes"] {
		if err := validateReviewDetailNotesLength(d, notes); err != nil {
			return err
		}
	}
	if visited["contact-phone"] {
		return validateReviewDetailContactPhone(d, contactPhone)
	}
	return nil
}

// reviewDetailCreateAttributes sends the documented default of
// --demo-account-required when no demo flag was given, because App Store
// Connect may otherwise save true.
func reviewDetailCreateAttributes(attrs *asc.AppStoreReviewDetailCreateAttributes) *asc.AppStoreReviewDetailCreateAttributes {
	create := asc.AppStoreReviewDetailCreateAttributes{}
	if attrs != nil {
		create = *attrs
	}
	if create.DemoAccountRequired == nil && create.DemoAccountName == nil && create.DemoAccountPassword == nil {
		required := false
		create.DemoAccountRequired = &required
	}
	return &create
}

func validateReviewDetailNotesLength(d *shared.Deps, notes string) error {
	message := validation.ReviewNotesOverLimit("--notes", notes)
	if message == "" {
		return nil
	}
	return reportReviewDetailUsageError(d, shared.UsageErrorInvalidValue, shared.DiagnosticInvalidInput, "--notes", message)
}

// validateReviewDetailContactPhone rejects only +1 numbers whose digit count
// cannot be a North American number. App Store Connect accepts numbers without
// a plus sign and validates other country codes against numbering data the CLI
// does not carry, so every other value is left to App Store Connect.
func validateReviewDetailContactPhone(d *shared.Deps, contactPhone string) error {
	count, ok := validation.NANPNationalDigitCount(contactPhone)
	if !ok || count == validation.NANPNationalNumberDigits {
		return nil
	}
	message := fmt.Sprintf(
		"--contact-phone has %d digits after +1; North American (+1) numbers need exactly %d (3-digit area code and 7-digit number), for example +1 408 555 0100",
		count,
		validation.NANPNationalNumberDigits,
	)
	return reportReviewDetailUsageError(d, shared.UsageErrorInvalidValue, shared.DiagnosticInvalidInput, "--contact-phone", message)
}

// validateReviewDetailCreateContacts requires the contact fields App Store
// Connect demands on a new review detail; it rejects the POST one missing field
// at a time.
func validateReviewDetailCreateContacts(d *shared.Deps, visited map[string]bool, values map[string]string) error {
	var missing []string
	for _, name := range reviewDetailCreateContactFlags {
		if !visited[name] || strings.TrimSpace(values[name]) == "" {
			missing = append(missing, "--"+name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	message := fmt.Sprintf(
		"review details-create needs %s; App Store Connect rejects a new review detail without them. To change a version that already has review details, use asc review details-update or --if-exists update.",
		strings.Join(missing, " and "),
	)
	return reportReviewDetailUsageError(d, shared.UsageErrorMissingRequired, shared.DiagnosticRequiredInputMissing, missing[0], message)
}

// reportReviewDetailUsageError prints one diagnostic line and returns a usage
// error (exit 2) without the full usage page.
func reportReviewDetailUsageError(d *shared.Deps, kind shared.UsageErrorKind, code shared.DiagnosticCode, parameter, message string) error {
	fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", message)
	return shared.WithDiagnostic(shared.NewReportedUsageError(kind, message), code, parameter)
}
