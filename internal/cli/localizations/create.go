package localizations

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// LocalizationsCreateCommand returns the create localizations subcommand.
func newLocalizationsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version", "appStoreVersions", "App Store version ID, or a version string with --app (required)")
	shared.BindFlagAlias(fs, "version-id", "version")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	shared.BindFlagAlias(fs, "app-id", "app")
	var platform localizationPlatformFlag
	fs.Var(&platform, "platform", "Platform for version strings: IOS, MAC_OS, TV_OS, VISION_OS")
	locale := fs.String("locale", "", "Locale code to create (required; use canonical ASC values like en-US, ja, ar-SA, zh-Hans)")
	description := fs.String("description", "", "App description")
	keywords := fs.String("keywords", "", "Search keywords")
	whatsNew := fs.String("whats-new", "", "What's new text")
	promotionalText := fs.String("promotional-text", "", "Promotional text")
	supportURL := fs.String("support-url", "", "Support URL")
	marketingURL := fs.String("marketing-url", "", "Marketing URL")
	ifExists := shared.BindIfExistsFlag(fs, shared.IfExistsSkip, shared.IfExistsUpdate)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc localizations create --version \"VERSION_ID\" --locale \"LOCALE\" [flags]",
		ShortHelp:  "Create a new locale for an app store version.",
		LongHelp: `Create a new locale for an app store version.

--version accepts a version ID, or a version string such as 1.2.3 with --app
(or ASC_APP_ID). Use --platform when the string exists on multiple platforms.
With a version ID, the app selected by --app, ASC_APP_ID, or the CLI config
must own that version before the locale can be created.

Use canonical App Store Connect locale identifiers when possible. Common accepted
forms include en-US, es-MX, de-DE, ja, ar-SA, zh-Hans, and zh-Hant.

To inspect the shared CLI locale catalog for a version, run:
  asc localizations supported-locales --version "VERSION_ID"

Common failures:
  "ar" is usually rejected; use "ar-SA"
  "de" should usually be "de-DE"
  use "zh-Hans" or "zh-Hant" instead of "zh-Hans-CN" or "zh-Hant-TW"

Examples:
  asc localizations create --version "VERSION_ID" --locale "ja"
  asc localizations create --version "VERSION_ID" --locale "ar-SA" --description "Arabic app" --keywords "arabic,productivity"
  asc localizations create --version "VERSION_ID" --locale "zh-Hans" --description "Simplified Chinese app" --keywords "simplified,chinese"
  asc localizations create --version "VERSION_ID" --locale "de-DE" --description "Meine App" --support-url "https://example.com/support"
  asc localizations create --version "VERSION_ID" --locale "ja" --description "日本語" --if-exists update

--if-exists controls what happens when App Store Connect answers 409 because
the locale already exists on that version. fail (default) returns the error.
skip reads the existing localization back, prints it unchanged, and exits 0.
update applies the same fields to the existing localization with
PATCH /v1/appStoreVersionLocalizations/{id}; when no metadata field was
supplied there is nothing to apply, so update behaves like skip. Any other
409 keeps failing.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := platform.checkConflict(d); err != nil {
				return err
			}
			if platform.provided && platform.value == "" {
				return shared.WithJSONRecoveryHint(d.UsageError("--platform must not be empty"), platformValuesHint)
			}

			vid := strings.TrimSpace(*versionID)
			if vid == "" {
				return d.RequiredFlag("--version")
			}

			normalizedPlatform, err := normalizeLocalizationVersionSelector(d, vid, *appID, platform.value)
			if err != nil {
				return err
			}

			localeValue := strings.TrimSpace(*locale)
			if localeValue == "" {
				return d.RequiredFlag("--locale")
			}
			normalizedLocale, err := shared.CanonicalizeAppStoreLocalizationLocale(localeValue)
			if err != nil {
				return d.UsageError(err.Error())
			}
			localeValue = normalizedLocale

			ifExistsMode, err := d.ParseIfExistsMode(*ifExists, shared.IfExistsSkip, shared.IfExistsUpdate)
			if err != nil {
				return err
			}

			attrs := asc.AppStoreVersionLocalizationAttributes{
				Locale:          localeValue,
				Description:     strings.TrimSpace(*description),
				Keywords:        strings.TrimSpace(*keywords),
				WhatsNew:        strings.TrimSpace(*whatsNew),
				PromotionalText: strings.TrimSpace(*promotionalText),
				SupportURL:      strings.TrimSpace(*supportURL),
				MarketingURL:    strings.TrimSpace(*marketingURL),
			}
			if err := shared.ValidateVersionLocalizationAttributes(attrs); err != nil {
				return d.UsageError(err.Error())
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("localizations create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			vid, err = ResolveVersionIDForMutation(requestCtx, d, client, vid, *appID, normalizedPlatform)
			if err != nil {
				return fmt.Errorf("localizations create: %w", err)
			}

			resp, err := client.CreateAppStoreVersionLocalization(requestCtx, vid, attrs.CreateAttributes())
			created := err == nil
			if err != nil {
				existing, handled, resolveErr := shared.ResolveIfExistsConflict(ifExistsMode, err, localizationsCreateExistsCodes, func() (*asc.AppStoreVersionLocalizationResponse, bool, error) {
					return findExistingVersionLocalization(requestCtx, client, vid, localeValue)
				})
				if resolveErr != nil {
					wrapped := fmt.Errorf("localizations create: failed to create: %w", resolveErr)
					if asc.IsNotFound(resolveErr) && !shared.IsAppStoreVersionString(strings.TrimSpace(*versionID)) {
						return withVersionIDNotFoundRecovery(wrapped)
					}
					return withVersionLocalizationCreateConflictHint(ifExistsMode, fs, vid, localeValue, attrs, wrapped)
				}
				if !handled {
					return fmt.Errorf("localizations create: failed to create: %w", err)
				}
				outcome := "left unchanged"
				if ifExistsMode == shared.IfExistsUpdate && hasUpdatableVersionLocalizationFields(attrs) {
					updated, updateErr := client.UpdateAppStoreVersionLocalization(requestCtx, existing.Data.ID, attrs.UpdateAttributes())
					if updateErr != nil {
						return fmt.Errorf("localizations create: update existing localization %s: %w", existing.Data.ID, updateErr)
					}
					resp = updated
					outcome = "updated it in place"
				} else {
					// The collection item found by the read-back is not Apple's
					// single-resource envelope, so re-read the localization by ID
					// and print Apple's own response unmodified.
					detail, detailErr := client.GetAppStoreVersionLocalization(requestCtx, existing.Data.ID)
					if detailErr != nil {
						return fmt.Errorf("localizations create: read existing localization %s: %w", existing.Data.ID, detailErr)
					}
					resp = detail
				}
				fmt.Fprintf(d.IO.ErrOut, "localizations create: locale %s already exists on version %s as %s; %s (--if-exists %s)\n",
					localeValue, vid, existing.Data.ID, outcome, ifExistsMode)
			}

			// The create-readiness warning describes a locale that was just
			// created from these attributes. When --if-exists resolved a
			// duplicate, nothing was created and the existing localization may
			// already carry the omitted fields, so the warning would be wrong.
			submitOpts := shared.SubmitReadinessOptions{}
			var submitWarningLookupErr error
			if created && strings.TrimSpace(attrs.WhatsNew) == "" {
				submitOpts, submitWarningLookupErr = shared.ResolveSubmitReadinessOptionsForVersion(requestCtx, client, vid, "", "")
				if submitWarningLookupErr != nil {
					submitOpts = shared.SubmitReadinessOptions{}
				}
			}
			warnings := make([]shared.SubmitReadinessCreateWarning, 0, 1)
			if created {
				if warning, ok := shared.SubmitReadinessCreateWarningForLocaleWithOptions(localeValue, attrs, shared.SubmitReadinessCreateModeApplied, submitOpts); ok {
					warnings = append(warnings, warning)
				}
			}

			if err := d.PrintOutput(resp, *output.Output, *output.Pretty); err != nil {
				return err
			}
			if err := shared.PrintSubmitReadinessCreateWarnings(d.IO.ErrOut, warnings); err != nil {
				return err
			}
			if submitWarningLookupErr == nil || len(warnings) > 0 {
				return nil
			}

			localeLabel := strings.TrimSpace(resp.Data.Attributes.Locale)
			if localeLabel == "" {
				localeLabel = localeValue
			}
			if localeLabel == "" {
				localeLabel = "<unknown>"
			}
			_, err = fmt.Fprintf(
				d.IO.ErrOut,
				"Warning: locale %s was created without whatsNew, but the CLI could not determine whether this version is an app update: %v\n",
				localeLabel,
				submitWarningLookupErr,
			)
			return err
		},
	}
}

// localizationsCreateExistsCodes lists the Apple 409 codes that mean the locale
// already exists on POST /v1/appStoreVersionLocalizations. Apple answers the
// duplicate with ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE on the
// /data/attributes/locale pointer; the detail names the locale and suggests
// updating instead. STATE_ERROR.* (version not editable) is not an existence
// conflict and keeps failing.
var localizationsCreateExistsCodes = []string{"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE"}

// findExistingVersionLocalization reads back the localization a 409 conflict
// referred to, keyed by locale. It reports found=false when the version has no
// such locale so the caller can surface the original conflict.
func findExistingVersionLocalization(ctx context.Context, client *asc.Client, versionID, locale string) (*asc.AppStoreVersionLocalizationResponse, bool, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	firstPage, err := client.GetAppStoreVersionLocalizations(ctx, versionID, asc.Limit[asc.AppStoreVersionLocalizationsOption](200))
	if err != nil {
		return nil, false, err
	}
	resourcePath := fmt.Sprintf("/v1/appStoreVersions/%s/appStoreVersionLocalizations", versionID)
	allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		if err := asc.ValidateVersionLocalizationNextURL(nextURL, resourcePath); err != nil {
			return nil, err
		}
		return client.GetAppStoreVersionLocalizations(ctx, versionID, asc.NextURL[asc.AppStoreVersionLocalizationsOption](nextURL))
	})
	if err != nil {
		return nil, false, err
	}
	localizations, ok := allPages.(*asc.AppStoreVersionLocalizationsResponse)
	if !ok {
		return nil, false, fmt.Errorf("unexpected localizations response type: %T", allPages)
	}
	for _, candidate := range localizations.Data {
		if strings.EqualFold(strings.TrimSpace(candidate.Attributes.Locale), locale) {
			return &asc.AppStoreVersionLocalizationResponse{Data: candidate}, true, nil
		}
	}
	return nil, false, nil
}

// hasUpdatableVersionLocalizationFields reports whether the caller supplied any
// attribute the PATCH can carry. A locale-only create has nothing to update, so
// --if-exists update resolves it like skip instead of sending an empty PATCH
// that a non-editable localization could reject.
func hasUpdatableVersionLocalizationFields(attrs asc.AppStoreVersionLocalizationAttributes) bool {
	return strings.TrimSpace(attrs.Description) != "" ||
		strings.TrimSpace(attrs.Keywords) != "" ||
		strings.TrimSpace(attrs.WhatsNew) != "" ||
		strings.TrimSpace(attrs.PromotionalText) != "" ||
		strings.TrimSpace(attrs.SupportURL) != "" ||
		strings.TrimSpace(attrs.MarketingURL) != ""
}

func withVersionLocalizationCreateConflictHint(
	mode shared.IfExistsMode,
	fs *flag.FlagSet,
	versionID, locale string,
	attrs asc.AppStoreVersionLocalizationAttributes,
	err error,
) error {
	if mode != shared.IfExistsFail || !shared.IsIfExistsConflict(err, localizationsCreateExistsCodes) {
		return err
	}
	var skipLine string
	if skipRerun := shared.IfExistsSkipRerun("asc localizations create", fs); skipRerun != "" {
		skipLine = fmt.Sprintf("If locale %s already exists on version %s, rerun with --if-exists skip to read it back and exit 0 without changing it: %s", locale, versionID, skipRerun)
	} else if locale != "" && versionID != "" {
		skipLine = fmt.Sprintf("If locale %s already exists on version %s, rerun the same command with --if-exists skip to read it back and exit 0 without changing it.", locale, versionID)
	} else {
		skipLine = "If this locale already exists on the version, rerun the same command with --if-exists skip to read it back and exit 0 without changing it."
	}

	var updateLine string
	quotedVersion, okVersion := shared.ShellQuote(versionID)
	quotedLocale, okLocale := shared.ShellQuote(locale)
	switch {
	case okVersion && okLocale && hasUpdatableVersionLocalizationFields(attrs):
		updateLine = fmt.Sprintf("To update this localization instead, rerun the same command with --if-exists update or run `asc localizations update --version %s --locale %s ...`.", quotedVersion, quotedLocale)
	case okVersion && okLocale:
		updateLine = fmt.Sprintf("To modify this localization, pass field flags with --if-exists update or run `asc localizations update --version %s --locale %s ...`.", quotedVersion, quotedLocale)
	default:
		updateLine = "To update this localization instead, rerun with --if-exists update or run asc localizations update."
	}

	jsonHint := "This locale already exists on the version. Rerun with --if-exists skip to read it back unchanged, or pass field flags with --if-exists update (or asc localizations update --version VERSION_ID --locale LOCALE) to modify it."
	if hasUpdatableVersionLocalizationFields(attrs) {
		jsonHint = "This locale already exists on the version. Rerun the same command with --if-exists update (or use asc localizations update --version VERSION_ID --locale LOCALE) to apply these fields, or --if-exists skip to read it back unchanged."
	}
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: skipLine + "\nHint: " + updateLine}, jsonHint),
		shared.DiagnosticResourceConflict,
		"--locale",
	)
}
