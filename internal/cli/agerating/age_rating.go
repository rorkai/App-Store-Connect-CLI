package agerating

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

var ageRatingLevelValues = []string{
	"NONE",
	"INFREQUENT_OR_MILD",
	"FREQUENT_OR_INTENSE",
	"INFREQUENT",
	"FREQUENT",
}

var ageRatingOverrideValues = []string{
	"NONE",
	"NINE_PLUS",
	"THIRTEEN_PLUS",
	"SIXTEEN_PLUS",
	"SEVENTEEN_PLUS",
	"UNRATED",
}

var ageRatingOverrideV2Values = []string{
	"NONE",
	"NINE_PLUS",
	"THIRTEEN_PLUS",
	"SIXTEEN_PLUS",
	"EIGHTEEN_PLUS",
	"UNRATED",
}

var koreaAgeRatingOverrideValues = []string{
	"NONE",
	"ALL",
	"TWELVE_PLUS",
	"FIFTEEN_PLUS",
	"NINETEEN_PLUS",
}

var kidsAgeBandValues = []string{
	"FIVE_AND_UNDER",
	"SIX_TO_EIGHT",
	"NINE_TO_ELEVEN",
}

// NewAgeRatingCommand returns the age rating command with subcommands, built
// on d.
func NewAgeRatingCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "age-rating",
		ShortUsage: "asc age-rating <subcommand> [flags]",
		ShortHelp:  "Manage App Store age rating declarations.",
		LongHelp: `Manage App Store age rating declarations for an app, app info, or version.

Examples:
  asc age-rating view --app APP_ID
  asc age-rating view --app-info-id APP_INFO_ID
  asc age-rating edit --app APP_ID --kids-age-band FIVE_AND_UNDER --gambling false`,
	},
		newAgeRatingViewCommand(d),
		newAgeRatingEditCommand(d),
		newAgeRatingAuditCommand(d),
	)
}

// newAgeRatingViewCommand returns the age-rating view subcommand built on d.
func newAgeRatingViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("age-rating view", flag.ExitOnError)

	appID := fs.String("app", "", "App ID (required unless --app-info-id or --version-id is provided)")
	appInfoID := shared.BindResourceIDFlag(fs, "app-info-id", "appInfos", "App info ID (optional)")
	shared.BindFlagAlias(fs, "app-info", "app-info-id")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (optional)")
	fields := fs.String("fields", "", "Sparse fields: "+strings.Join(shared.AgeRatingDeclarationSparseFields, ", "))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc age-rating view --app APP_ID [flags]",
		ShortHelp:  "View an age rating declaration.",
		LongHelp: `Get the current age rating declaration.

Examples:
  asc age-rating view --app APP_ID
  asc age-rating view --app-info-id APP_INFO_ID
  asc age-rating view --app-info-id APP_INFO_ID --fields socialMedia,socialMediaAgeRestricted
  asc age-rating view --version-id VERSION_ID`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			appInfoValue := strings.TrimSpace(*appInfoID)
			versionValue := strings.TrimSpace(*versionID)
			appSelector := d.ResolveAppSelector(*appID).ForRead(appInfoValue, versionValue)
			appValue := strings.TrimSpace(appSelector.Value)

			if appInfoValue != "" && versionValue != "" {
				return conflictingAppInfoVersionError(d)
			}
			if appInfoValue == "" && versionValue == "" && appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}
			fieldValues, err := shared.NormalizeSelection(*fields, shared.AgeRatingDeclarationSparseFields, "--fields")
			if err != nil {
				return d.UsageErr(err)
			}
			fieldsProvided := shared.FlagProvided(fs, "fields")
			if fieldsProvided && len(fieldValues) == 0 {
				return d.InvalidUsageError("--fields must not be empty")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("age-rating view: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if appValue != "" {
				appValue, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
				if err != nil {
					return fmt.Errorf("age-rating view: resolve app: %w", err)
				}
			}

			if d.ResolveAppID(*appID) != "" {
				requestCtx = asc.WithNoRedirectReads(requestCtx)
			}
			resp, err := fetchAgeRatingDeclaration(requestCtx, d, client, appValue, appInfoValue, versionValue, fieldValues)
			if err != nil {
				return fmt.Errorf("age-rating view: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAgeRatingEditCommand returns the age-rating edit subcommand built on d.
func newAgeRatingEditCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("age-rating edit", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "ageRatingDeclarations", "Age rating declaration ID (optional; cannot be combined with scope selectors)")
	appID := fs.String("app", "", "App ID (required unless --id, --app-info-id, or --version-id is provided)")
	appInfoID := shared.BindResourceIDFlag(fs, "app-info-id", "appInfos", "App info ID (optional)")
	shared.BindFlagAlias(fs, "app-info", "app-info-id")
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (optional)")
	allNone := fs.Bool("all-none", false, "Set all ratings to NONE/false (safe default for apps with no objectionable content)")

	// Boolean content descriptors
	datingAndRelationships := fs.String("dating-and-relationships", "", "Dating and relationships (true/false)")
	sharedLocation := fs.String("shared-location", "", "Shared location (true/false)")
	advertising := fs.String("advertising", "", "Contains advertising (true/false)")
	gambling := fs.String("gambling", "", "Real gambling content (true/false)")
	healthOrWellnessTopics := fs.String("health-or-wellness-topics", "", "Health or wellness topics (true/false)")
	lootBox := fs.String("loot-box", "", "Loot box mechanics (true/false)")
	messagingAndChat := fs.String("messaging-and-chat", "", "Messaging and chat (true/false)")
	parentalControls := fs.String("parental-controls", "", "Parental controls (true/false)")
	ageAssurance := fs.String("age-assurance", "", "Age assurance (true/false)")
	socialMedia := fs.String("social-media", "", "Social media features (true/false)")
	socialMediaAgeRestricted := fs.String("social-media-age-restricted", "", "Social media is age-restricted (true/false)")
	unrestrictedWebAccess := fs.String("unrestricted-web-access", "", "Unrestricted web access (true/false)")
	userGeneratedContent := fs.String("user-generated-content", "", "User-generated content (true/false)")

	// Enum content descriptors (NONE, INFREQUENT_OR_MILD, FREQUENT_OR_INTENSE)
	alcoholTobaccoDrug := fs.String("alcohol-tobacco-drug-use", "", "Alcohol/tobacco/drug references: NONE, INFREQUENT, FREQUENT")
	contests := fs.String("contests", "", "Contests: NONE, INFREQUENT, FREQUENT")
	gamblingSimulated := fs.String("gambling-simulated", "", "Simulated gambling: NONE, INFREQUENT, FREQUENT")
	gunsOrOtherWeapons := fs.String("guns-or-other-weapons", "", "Guns or other weapons: NONE, INFREQUENT, FREQUENT")
	medicalTreatment := fs.String("medical-treatment", "", "Medical/treatment information: NONE, INFREQUENT, FREQUENT")
	profanityHumor := fs.String("profanity-humor", "", "Profanity or crude humor: NONE, INFREQUENT, FREQUENT")
	sexualContentNudity := fs.String("sexual-content-nudity", "", "Sexual content or nudity: NONE, INFREQUENT, FREQUENT")
	sexualContentGraphicNudity := fs.String("sexual-content-graphic-nudity", "", "Graphic sexual content or nudity: NONE, INFREQUENT, FREQUENT")
	horrorFear := fs.String("horror-fear", "", "Horror or fear themes: NONE, INFREQUENT, FREQUENT")
	matureSuggestive := fs.String("mature-suggestive", "", "Mature or suggestive themes: NONE, INFREQUENT, FREQUENT")
	violenceCartoon := fs.String("violence-cartoon", "", "Cartoon/fantasy violence: NONE, INFREQUENT, FREQUENT")
	violenceRealistic := fs.String("violence-realistic", "", "Realistic violence: NONE, INFREQUENT, FREQUENT")
	violenceRealisticGraphic := fs.String("violence-realistic-graphic", "", "Prolonged graphic/sadistic violence: NONE, INFREQUENT, FREQUENT")

	// Other
	kidsAgeBand := fs.String("kids-age-band", "", "Kids age band: FIVE_AND_UNDER, SIX_TO_EIGHT, NINE_TO_ELEVEN")
	ageRatingOverride := fs.String("age-rating-override", "", "Deprecated age rating override: NONE, NINE_PLUS, THIRTEEN_PLUS, SIXTEEN_PLUS, SEVENTEEN_PLUS, UNRATED")
	ageRatingOverrideV2 := fs.String("age-rating-override-v2", "", "Age rating override v2: NONE, NINE_PLUS, THIRTEEN_PLUS, SIXTEEN_PLUS, EIGHTEEN_PLUS, UNRATED")
	koreaAgeRatingOverride := fs.String("korea-age-rating-override", "", "Korea age rating override: NONE, ALL, TWELVE_PLUS, FIFTEEN_PLUS, NINETEEN_PLUS")
	gracNumber := fs.String("grac-rating-classification-number", "", "Korea GRAC rating classification number")
	clearGracNumber := fs.Bool("clear-grac-rating-classification-number", false, "Clear the Korea GRAC rating classification number")
	developerAgeRatingInfoURL := fs.String("developer-age-rating-info-url", "", "Developer age rating information URL")

	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "edit",
		ShortUsage: "asc age-rating edit (--app APP_ID | --id DECLARATION_ID) [flags]",
		ShortHelp:  "Update an age rating declaration.",
		LongHelp: `Update an age rating declaration.

Use --all-none to set all ratings to their safe defaults (NONE/false) in one
command, then override individual fields as needed.

App Store Connect accepts --social-media true only when user-generated content
is true. It accepts --social-media-age-restricted true only when age assurance
and social media are both true. Include the matching prerequisite flags when
enabling these fields unless the declaration already stores them as true.

--id is an unscoped direct target. Do not combine it with --app, --app-info-id,
--version-id, ASC_APP_ID, or a stored app config; omit --id to edit a scoped target.
For a scoped edit, omit --id. Use --app alone to select its current App Info,
or add one of --app-info-id APP_INFO_ID or --version-id VERSION_ID to bind the
target; those target flags may also be used without --app.

Examples:
  asc age-rating edit --app APP_ID --all-none
  asc age-rating edit --app APP_ID --all-none --unrestricted-web-access true
  asc age-rating edit --id DECLARATION_ID --gambling false --kids-age-band FIVE_AND_UNDER
  ASC_APP_ID= asc age-rating edit --id DECLARATION_ID --gambling false
  asc age-rating edit --app APP_ID --social-media true --user-generated-content true
  asc age-rating edit --app APP_ID --social-media-age-restricted true --age-assurance true --social-media true --user-generated-content true`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return d.UsageErrorf("unexpected argument(s): %s", strings.Join(args, " "))
			}

			var idFlagProvided, appFlagProvided, appInfoFlagProvided, versionFlagProvided bool
			var emptyBooleanFlag string
			fs.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "id":
					idFlagProvided = true
				case "app":
					appFlagProvided = true
				case "app-info-id", "app-info":
					appInfoFlagProvided = true
				case "version-id":
					versionFlagProvided = true
				case "dating-and-relationships", "shared-location":
					if strings.TrimSpace(f.Value.String()) == "" {
						emptyBooleanFlag = f.Name
					}
				}
			})

			idValue := strings.TrimSpace(*id)
			appInfoValue := strings.TrimSpace(*appInfoID)
			versionValue := strings.TrimSpace(*versionID)
			appSelector := d.ResolveAppSelector(*appID)
			appValue := strings.TrimSpace(appSelector.Value)

			if idFlagProvided || idValue != "" {
				if appFlagProvided || appValue != "" {
					err := d.InvalidUsageError("--id cannot be combined with --app, ASC_APP_ID, or a configured app; omit --id to edit the selected app scope. For direct mode, set ASC_APP_ID= and omit --app and other scope selectors.")
					return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, "Omit --id to edit the selected app scope (or pass --app APP_ID), or clear ASC_APP_ID= and omit --app, --app-info-id, and --version-id for direct --id mode."), shared.DiagnosticConflictingInput, "--id")
				}
				if appInfoFlagProvided || appInfoValue != "" {
					err := d.InvalidUsageError("--id cannot be combined with --app-info-id; omit --id to edit the selected app-info scope. For direct mode, set ASC_APP_ID= and omit --app-info-id and other scope selectors.")
					return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, "Omit --id to edit the selected app-info scope, or omit --app-info-id (and clear ASC_APP_ID=) for direct --id mode."), shared.DiagnosticConflictingInput, "--id")
				}
				if versionFlagProvided || versionValue != "" {
					err := d.InvalidUsageError("--id cannot be combined with --version-id; omit --id to edit the selected version scope. For direct mode, set ASC_APP_ID= and omit --version-id and other scope selectors.")
					return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, "Omit --id to edit the selected version scope, or omit --version-id (and clear ASC_APP_ID=) for direct --id mode."), shared.DiagnosticConflictingInput, "--id")
				}
			}

			if idValue == "" {
				if appInfoValue != "" && versionValue != "" {
					return conflictingAppInfoVersionError(d)
				}
				if appInfoValue == "" && versionValue == "" && appValue == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --id or --app is required (or set ASC_APP_ID)")
					return shared.MissingRequiredUsageError("")
				}
			}

			if emptyBooleanFlag != "" {
				return d.InvalidUsageErrorf("--%s must be true or false", emptyBooleanFlag)
			}

			values := map[string]string{
				// Boolean content descriptors
				"dating-and-relationships":    *datingAndRelationships,
				"shared-location":             *sharedLocation,
				"advertising":                 *advertising,
				"gambling":                    *gambling,
				"health-or-wellness-topics":   *healthOrWellnessTopics,
				"loot-box":                    *lootBox,
				"messaging-and-chat":          *messagingAndChat,
				"parental-controls":           *parentalControls,
				"age-assurance":               *ageAssurance,
				"social-media":                *socialMedia,
				"social-media-age-restricted": *socialMediaAgeRestricted,
				"unrestricted-web-access":     *unrestrictedWebAccess,
				"user-generated-content":      *userGeneratedContent,
				// Enum content descriptors
				"alcohol-tobacco-drug-use":      *alcoholTobaccoDrug,
				"contests":                      *contests,
				"gambling-simulated":            *gamblingSimulated,
				"guns-or-other-weapons":         *gunsOrOtherWeapons,
				"medical-treatment":             *medicalTreatment,
				"profanity-humor":               *profanityHumor,
				"sexual-content-nudity":         *sexualContentNudity,
				"sexual-content-graphic-nudity": *sexualContentGraphicNudity,
				"horror-fear":                   *horrorFear,
				"mature-suggestive":             *matureSuggestive,
				"violence-cartoon":              *violenceCartoon,
				"violence-realistic":            *violenceRealistic,
				"violence-realistic-graphic":    *violenceRealisticGraphic,
				// Other
				"kids-age-band":                 *kidsAgeBand,
				"age-rating-override":           *ageRatingOverride,
				"age-rating-override-v2":        *ageRatingOverrideV2,
				"korea-age-rating-override":     *koreaAgeRatingOverride,
				"developer-age-rating-info-url": *developerAgeRatingInfoURL,
			}

			if *allNone {
				applyAllNoneDefaults(values)
			}

			gracProvided := shared.FlagProvided(fs, "grac-rating-classification-number")
			if gracProvided && *clearGracNumber {
				return d.InvalidUsageError("--grac-rating-classification-number cannot be combined with --clear-grac-rating-classification-number")
			}
			gracValue := strings.TrimSpace(*gracNumber)
			if gracProvided && gracValue == "" {
				return d.InvalidUsageError("--grac-rating-classification-number must not be empty")
			}
			attributes, err := buildAgeRatingAttributes(values)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := validateAgeRatingDependencies(d, attributes); err != nil {
				return err
			}

			if gracProvided {
				attributes.GracRatingClassificationNumber = &asc.NullableString{Value: &gracValue}
			}
			if *clearGracNumber {
				attributes.GracRatingClassificationNumber = &asc.NullableString{}
			}

			if !hasAgeRatingUpdates(attributes) {
				return d.UpdateFlagRequired(fs, allNone, datingAndRelationships, sharedLocation, advertising, gambling, healthOrWellnessTopics, lootBox, messagingAndChat, parentalControls, ageAssurance, socialMedia, socialMediaAgeRestricted, unrestrictedWebAccess, userGeneratedContent, alcoholTobaccoDrug, contests, gamblingSimulated, gunsOrOtherWeapons, medicalTreatment, profanityHumor, sexualContentNudity, sexualContentGraphicNudity, horrorFear, matureSuggestive, violenceCartoon, violenceRealistic, violenceRealisticGraphic, kidsAgeBand, ageRatingOverride, ageRatingOverrideV2, koreaAgeRatingOverride, gracNumber, clearGracNumber, developerAgeRatingInfoURL)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("age-rating edit: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if appValue != "" {
				appValue, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
				if err != nil {
					return fmt.Errorf("age-rating edit: resolve app: %w", err)
				}
			}

			var stored *asc.AgeRatingDeclarationAttributes
			if idValue == "" {
				idValue, stored, err = resolveAgeRatingDeclaration(requestCtx, d, client, appValue, appInfoValue, versionValue)
				if err != nil {
					return fmt.Errorf("age-rating edit: %w", err)
				}
			}

			resp, err := client.UpdateAgeRatingDeclaration(requestCtx, idValue, attributes)
			if err != nil {
				return explainAgeRatingEditError(requestCtx, client, err, appValue, appInfoValue, stored, attributes)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// ageRatingAttributeFlags maps each AgeRatingDeclarationUpdateRequest
// attribute to the edit flag that sets it.
var ageRatingAttributeFlags = map[string]string{
	"datingAndRelationships":                      "--dating-and-relationships",
	"sharedLocation":                              "--shared-location",
	"advertising":                                 "--advertising",
	"gambling":                                    "--gambling",
	"healthOrWellnessTopics":                      "--health-or-wellness-topics",
	"lootBox":                                     "--loot-box",
	"messagingAndChat":                            "--messaging-and-chat",
	"parentalControls":                            "--parental-controls",
	"ageAssurance":                                "--age-assurance",
	"socialMedia":                                 "--social-media",
	"socialMediaAgeRestricted":                    "--social-media-age-restricted",
	"unrestrictedWebAccess":                       "--unrestricted-web-access",
	"userGeneratedContent":                        "--user-generated-content",
	"alcoholTobaccoOrDrugUseOrReferences":         "--alcohol-tobacco-drug-use",
	"contests":                                    "--contests",
	"gamblingSimulated":                           "--gambling-simulated",
	"gunsOrOtherWeapons":                          "--guns-or-other-weapons",
	"medicalOrTreatmentInformation":               "--medical-treatment",
	"profanityOrCrudeHumor":                       "--profanity-humor",
	"sexualContentOrNudity":                       "--sexual-content-nudity",
	"sexualContentGraphicAndNudity":               "--sexual-content-graphic-nudity",
	"horrorOrFearThemes":                          "--horror-fear",
	"matureOrSuggestiveThemes":                    "--mature-suggestive",
	"violenceCartoonOrFantasy":                    "--violence-cartoon",
	"violenceRealistic":                           "--violence-realistic",
	"violenceRealisticProlongedGraphicOrSadistic": "--violence-realistic-graphic",
	"kidsAgeBand":                                 "--kids-age-band",
	"ageRatingOverride":                           "--age-rating-override",
	"ageRatingOverrideV2":                         "--age-rating-override-v2",
	"koreaAgeRatingOverride":                      "--korea-age-rating-override",
	"gracRatingClassificationNumber":              "--grac-rating-classification-number",
	"developerAgeRatingInfoUrl":                   "--developer-age-rating-info-url",
}

// ageRatingPrerequisiteFlags maps the STATE_ERROR codes App Store Connect uses
// for answers that contradict each other, not for an app info it has locked.
var ageRatingPrerequisiteFlags = map[string]string{
	"STATE_ERROR.SOCIAL_MEDIA_REQUIRES_USER_GENERATED_CONTENT":                        "--social-media",
	"STATE_ERROR.SOCIAL_MEDIA_AGE_RESTRICTED_REQUIRES_AGE_ASSURANCE_AND_SOCIAL_MEDIA": "--social-media-age-restricted",
}

const ageRatingMissingAnswerHint = "This declaration has no answer for %[1]s yet, and App Store Connect needs one. Pass %[1]s in the same command, or add --all-none to it, which also resets every answer you leave out."

const ageRatingMissingAnswersHint = "This declaration has no answer yet for %s. Pass them all in the same command, content levels as NONE, INFREQUENT, or FREQUENT and the others as true or false. Or add --all-none to it, which also resets every answer you leave out."

const ageRatingStateConflictHint = "App Store Connect changes the age rating only while its app info is editable, such as PREPARE_FOR_SUBMISSION. Check app info states with `asc apps info list --app APP_ID` and retry with --app-info-id APP_INFO_ID on an editable one, or create the next version with `asc versions create --app APP_ID --version NEXT_VERSION --platform PLATFORM` first."

const ageRatingEditableAppInfoHint shared.JSONHint = "App info APP_INFO_ID is not editable; the app's editable app info is EDITABLE_APP_INFO_ID. Retry with --app-info-id EDITABLE_APP_INFO_ID, or omit --app-info-id to let --app select it."

// editableAppInfoID returns the app info that --app alone would select when it
// differs from the explicit appInfoID and is editable, or "" when there is
// none to suggest.
func editableAppInfoID(ctx context.Context, client *asc.Client, appID, appInfoID string) string {
	if appID == "" || appInfoID == "" {
		return ""
	}
	candidates, err := client.ListAppInfoCandidatesForApp(ctx, appID)
	if err != nil {
		return ""
	}
	current := asc.CurrentAppInfoCandidates(candidates)
	var selected asc.AppInfoCandidate
	var ok bool
	if len(current) == 1 {
		selected, ok = current[0], true
	} else {
		selected, ok = shared.AutoSelectAppInfo(current)
	}
	if !ok || selected.ID == "" || selected.ID == appInfoID || !slices.Contains(shared.LocalizationEditableAppInfoStates, selected.State) {
		return ""
	}
	return selected.ID
}

// explainAgeRatingEditError classifies an App Store Connect 409 for the
// declaration PATCH and names the flag behind Apple's source pointer. The
// *asc.APIError stays in the chain, so the exit code and Apple's text are
// unchanged.
func explainAgeRatingEditError(ctx context.Context, client *asc.Client, err error, appID, appInfoID string, stored *asc.AgeRatingDeclarationAttributes, sent asc.AgeRatingDeclarationAttributes) error {
	wrapped := fmt.Errorf("age-rating edit: %w", err)
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict {
		return wrapped
	}
	for _, entry := range apiErr.Entries {
		attribute, found := strings.CutPrefix(entry.Pointer, "/data/attributes/")
		if flagName := ageRatingAttributeFlags[attribute]; found && flagName != "" {
			code := strings.TrimSpace(asc.SanitizeTerminalText(entry.Code))
			rejected := fmt.Errorf("age-rating edit: App Store Connect rejected %s (%s): %w", flagName, code, err)
			if entry.Code == "ENTITY_ERROR.ATTRIBUTE.REQUIRED" {
				hint := fmt.Sprintf(ageRatingMissingAnswerHint, flagName)
				if open := openAgeRatingFlags(apiErr.Entries, stored, sent); len(open) > 1 && slices.Contains(open, flagName) {
					hint = fmt.Sprintf(ageRatingMissingAnswersHint, strings.Join(open, ", "))
				}
				rejected = shared.WithRecoveryHints(rejected, hint, shared.JSONHint(hint))
			}
			return shared.WithDiagnostic(rejected, shared.DiagnosticInvalidInput, flagName)
		}
	}
	for _, code := range apiErr.AllCodes {
		if flagName := ageRatingPrerequisiteFlags[code]; flagName != "" {
			return shared.WithDiagnostic(wrapped, shared.DiagnosticInvalidInput, flagName)
		}
	}
	if strings.HasPrefix(apiErr.Code, "STATE_ERROR") {
		if editable := editableAppInfoID(ctx, client, appID, appInfoID); editable != "" {
			return shared.WithDiagnostic(shared.WithRecoveryTemplate(wrapped, ageRatingEditableAppInfoHint,
				"EDITABLE_APP_INFO_ID", asc.SanitizeTerminalText(editable),
				"APP_INFO_ID", asc.SanitizeTerminalText(appInfoID),
			), shared.DiagnosticStateNotReady, "")
		}
		return shared.WithDiagnostic(shared.WithRecoveryHints(wrapped, ageRatingStateConflictHint, ageRatingStateConflictHint), shared.DiagnosticStateNotReady, "")
	}
	return shared.WithDiagnostic(wrapped, shared.DiagnosticResourceConflict, "")
}

// openAgeRatingFlags lists the edit flags of the content questions that App
// Store Connect named as unanswered, and of those that neither the stored
// declaration nor the sent update answers. stored is nil when it was not read.
func openAgeRatingFlags(entries []asc.APIErrorEntry, stored *asc.AgeRatingDeclarationAttributes, sent asc.AgeRatingDeclarationAttributes) []string {
	questions := slices.Concat(allNoneBoolFlags, allNoneEnumFlags)
	open := map[string]bool{}
	for _, entry := range entries {
		attribute, _ := strings.CutPrefix(entry.Pointer, "/data/attributes/")
		flagName := ageRatingAttributeFlags[attribute]
		if entry.Code == "ENTITY_ERROR.ATTRIBUTE.REQUIRED" && slices.Contains(questions, strings.TrimPrefix(flagName, "--")) {
			open[flagName] = true
		}
	}
	if stored != nil {
		answered := map[string]bool{}
		for _, attributes := range []asc.AgeRatingDeclarationAttributes{*stored, sent} {
			data, err := json.Marshal(attributes)
			if err != nil {
				continue
			}
			var values map[string]any
			if err := json.Unmarshal(data, &values); err != nil {
				continue
			}
			for attribute, value := range values {
				if value != nil {
					answered[ageRatingAttributeFlags[attribute]] = true
				}
			}
		}
		for _, name := range questions {
			if !answered["--"+name] {
				open["--"+name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(open))
}

func validateAgeRatingDependencies(d *shared.Deps, attrs asc.AgeRatingDeclarationAttributes) error {
	if attrs.AgeRatingOverride != nil && attrs.AgeRatingOverrideV2 != nil {
		return d.InvalidUsageError("--age-rating-override cannot be combined with --age-rating-override-v2; pass only --age-rating-override-v2")
	}
	if boolIsTrue(nullableBoolValue(attrs.SocialMedia)) && boolIsFalse(attrs.UserGeneratedContent) {
		return d.InvalidUsageError("--social-media true cannot be combined with --user-generated-content false")
	}
	if boolIsTrue(nullableBoolValue(attrs.SocialMediaAgeRestricted)) && boolIsFalse(attrs.AgeAssurance) {
		return d.InvalidUsageError("--social-media-age-restricted true cannot be combined with --age-assurance false")
	}
	if boolIsTrue(nullableBoolValue(attrs.SocialMediaAgeRestricted)) && boolIsFalse(nullableBoolValue(attrs.SocialMedia)) {
		return d.InvalidUsageError("--social-media-age-restricted true cannot be combined with --social-media false")
	}
	if boolIsTrue(nullableBoolValue(attrs.SocialMediaAgeRestricted)) && boolIsFalse(attrs.UserGeneratedContent) {
		return d.InvalidUsageError("--social-media-age-restricted true cannot be combined with --user-generated-content false")
	}
	return nil
}

func boolIsTrue(value *bool) bool {
	return value != nil && *value
}

func boolIsFalse(value *bool) bool {
	return value != nil && !*value
}

func nullableBoolValue(value *asc.NullableBool) *bool {
	if value == nil {
		return nil
	}
	return value.Value
}

func fetchAgeRatingDeclaration(ctx context.Context, d *shared.Deps, client *asc.Client, appID, appInfoID, versionID string, fields []string) (*asc.AgeRatingDeclarationResponse, error) {
	if strings.TrimSpace(appID) != "" {
		ctx = asc.WithNoRedirectReads(ctx)
	}
	opts := []asc.AgeRatingDeclarationOption{asc.WithAgeRatingDeclarationFields(fields)}
	switch {
	case appInfoID != "":
		if strings.TrimSpace(appID) != "" {
			ownedAppInfoID, err := d.ResolveAppInfoIDWithFlag(ctx, client, appID, appInfoID, "--app-info-id")
			if err != nil {
				return nil, err
			}
			appInfoID = ownedAppInfoID
		}
		return client.GetAgeRatingDeclarationForAppInfo(ctx, appInfoID, opts...)
	case versionID != "":
		if strings.TrimSpace(appID) != "" {
			if _, err := shared.ResolveOwnedAppStoreVersionByID(ctx, client, appID, versionID, ""); err != nil {
				return nil, err
			}
		}
		return client.GetAgeRatingDeclarationForAppStoreVersion(ctx, versionID, opts...)
	default:
		appInfoID, err := resolveAppInfoIDForApp(ctx, d, client, appID)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve current app info: %w", err)
		}
		return client.GetAgeRatingDeclarationForAppInfo(ctx, appInfoID, opts...)
	}
}

func conflictingAppInfoVersionError(d *shared.Deps) error {
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(
			d.UsageError("only one of --app-info-id or --version-id is allowed"),
			"Pass only --app-info-id APP_INFO_ID or --version-id VERSION_ID, not both.",
		),
		shared.DiagnosticConflictingInput,
		"--version-id",
	)
}

// While a new version is in flight, an app has a live app info and one for the
// next version; like Deps.ResolveAppInfoIDWithFlag, select the next version's.
// Unlike it, read every page.
func resolveAppInfoIDForApp(ctx context.Context, d *shared.Deps, client *asc.Client, appID string) (string, error) {
	candidates, err := client.ListAppInfoCandidatesForApp(ctx, appID)
	if err != nil {
		return "", err
	}
	current := asc.CurrentAppInfoCandidates(candidates)
	if len(current) == 0 {
		return "", shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf(
			"no current app info found for app %q (%s); run `asc apps info list --app %q` to inspect candidates",
			appID,
			asc.FormatAppInfoCandidates(candidates),
			appID,
		)), shared.DiagnosticStateNotReady, "")
	}
	if len(current) == 1 && current[0].ID != "" {
		return current[0].ID, nil
	}
	if selected, ok := shared.AutoSelectAppInfo(current); ok {
		fmt.Fprintf(d.IO.ErrOut, "Multiple app infos found for app %s, auto-selected %s (%s).\n", appID, selected.ID, selected.State)
		return selected.ID, nil
	}
	return "", shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(
			d.AmbiguousUsageError(shared.AmbiguousAppInfoError(appID, "--app-info-id", current)),
			"Inspect candidates with asc apps info list --app APP_ID --output json, then pass one ID with --app-info-id APP_INFO_ID (or --version-id VERSION_ID).",
		),
		shared.DiagnosticConflictingInput,
		"--app-info-id",
	)
}

func resolveAgeRatingDeclaration(ctx context.Context, d *shared.Deps, client *asc.Client, appID, appInfoID, versionID string) (string, *asc.AgeRatingDeclarationAttributes, error) {
	resp, err := fetchAgeRatingDeclaration(ctx, d, client, appID, appInfoID, versionID, nil)
	if err != nil {
		return "", nil, err
	}
	if resp.Data.Type != asc.ResourceTypeAgeRatingDeclarations {
		return "", nil, fmt.Errorf("expected age rating declaration, got resource type %q", resp.Data.Type)
	}
	id := strings.TrimSpace(resp.Data.ID)
	if id == "" {
		return "", nil, fmt.Errorf("age rating declaration id is empty")
	}
	if resp.Data.AttributesOmitted() {
		return id, nil, nil
	}
	return id, &resp.Data.Attributes, nil
}

func buildAgeRatingAttributes(values map[string]string) (asc.AgeRatingDeclarationAttributes, error) {
	var attrs asc.AgeRatingDeclarationAttributes

	// Boolean content descriptors
	boolFields := []struct {
		flag string
		dest **bool
	}{
		{"dating-and-relationships", &attrs.DatingAndRelationships},
		{"shared-location", &attrs.SharedLocation},
		{"advertising", &attrs.Advertising},
		{"gambling", &attrs.Gambling},
		{"health-or-wellness-topics", &attrs.HealthOrWellnessTopics},
		{"loot-box", &attrs.LootBox},
		{"messaging-and-chat", &attrs.MessagingAndChat},
		{"parental-controls", &attrs.ParentalControls},
		{"age-assurance", &attrs.AgeAssurance},
		{"unrestricted-web-access", &attrs.UnrestrictedWebAccess},
		{"user-generated-content", &attrs.UserGeneratedContent},
	}
	for _, f := range boolFields {
		val, err := shared.ParseOptionalBoolFlag("--"+f.flag, values[f.flag])
		if err != nil {
			return attrs, err
		}
		*f.dest = val
	}
	nullableBoolFields := []struct {
		flag string
		dest **asc.NullableBool
	}{
		{"social-media", &attrs.SocialMedia},
		{"social-media-age-restricted", &attrs.SocialMediaAgeRestricted},
	}
	for _, f := range nullableBoolFields {
		val, err := shared.ParseOptionalBoolFlag("--"+f.flag, values[f.flag])
		if err != nil {
			return attrs, err
		}
		if val != nil {
			*f.dest = &asc.NullableBool{Value: val}
		}
	}

	// Enum content descriptors (NONE, INFREQUENT_OR_MILD, FREQUENT_OR_INTENSE)
	enumFields := []struct {
		flag    string
		dest    **string
		allowed []string
	}{
		{"alcohol-tobacco-drug-use", &attrs.AlcoholTobaccoOrDrugUseOrReferences, ageRatingLevelValues},
		{"contests", &attrs.Contests, ageRatingLevelValues},
		{"gambling-simulated", &attrs.GamblingSimulated, ageRatingLevelValues},
		{"guns-or-other-weapons", &attrs.GunsOrOtherWeapons, ageRatingLevelValues},
		{"medical-treatment", &attrs.MedicalOrTreatmentInformation, ageRatingLevelValues},
		{"profanity-humor", &attrs.ProfanityOrCrudeHumor, ageRatingLevelValues},
		{"sexual-content-nudity", &attrs.SexualContentOrNudity, ageRatingLevelValues},
		{"sexual-content-graphic-nudity", &attrs.SexualContentGraphicAndNudity, ageRatingLevelValues},
		{"horror-fear", &attrs.HorrorOrFearThemes, ageRatingLevelValues},
		{"mature-suggestive", &attrs.MatureOrSuggestiveThemes, ageRatingLevelValues},
		{"violence-cartoon", &attrs.ViolenceCartoonOrFantasy, ageRatingLevelValues},
		{"violence-realistic", &attrs.ViolenceRealistic, ageRatingLevelValues},
		{"violence-realistic-graphic", &attrs.ViolenceRealisticProlongedGraphicOrSadistic, ageRatingLevelValues},
		{"kids-age-band", &attrs.KidsAgeBand, kidsAgeBandValues},
		{"age-rating-override", &attrs.AgeRatingOverride, ageRatingOverrideValues},
		{"age-rating-override-v2", &attrs.AgeRatingOverrideV2, ageRatingOverrideV2Values},
		{"korea-age-rating-override", &attrs.KoreaAgeRatingOverride, koreaAgeRatingOverrideValues},
	}
	for _, f := range enumFields {
		val, err := parseOptionalEnumFlag("--"+f.flag, values[f.flag], f.allowed)
		if err != nil {
			return attrs, err
		}
		*f.dest = val
	}

	if raw := strings.TrimSpace(values["developer-age-rating-info-url"]); raw != "" {
		if _, err := url.ParseRequestURI(raw); err != nil {
			return attrs, fmt.Errorf("--developer-age-rating-info-url must be a valid URL")
		}
		attrs.DeveloperAgeRatingInfoURL = &raw
	}

	return attrs, nil
}

func hasAgeRatingUpdates(attrs asc.AgeRatingDeclarationAttributes) bool {
	return attrs.DatingAndRelationships != nil ||
		attrs.SharedLocation != nil ||
		attrs.Advertising != nil ||
		attrs.Gambling != nil ||
		attrs.HealthOrWellnessTopics != nil ||
		attrs.LootBox != nil ||
		attrs.MessagingAndChat != nil ||
		attrs.ParentalControls != nil ||
		attrs.AgeAssurance != nil ||
		attrs.SocialMedia != nil ||
		attrs.SocialMediaAgeRestricted != nil ||
		attrs.UnrestrictedWebAccess != nil ||
		attrs.UserGeneratedContent != nil ||
		attrs.AlcoholTobaccoOrDrugUseOrReferences != nil ||
		attrs.Contests != nil ||
		attrs.GamblingSimulated != nil ||
		attrs.GunsOrOtherWeapons != nil ||
		attrs.MedicalOrTreatmentInformation != nil ||
		attrs.ProfanityOrCrudeHumor != nil ||
		attrs.SexualContentOrNudity != nil ||
		attrs.SexualContentGraphicAndNudity != nil ||
		attrs.HorrorOrFearThemes != nil ||
		attrs.MatureOrSuggestiveThemes != nil ||
		attrs.ViolenceCartoonOrFantasy != nil ||
		attrs.ViolenceRealistic != nil ||
		attrs.ViolenceRealisticProlongedGraphicOrSadistic != nil ||
		attrs.KidsAgeBand != nil ||
		attrs.AgeRatingOverride != nil ||
		attrs.AgeRatingOverrideV2 != nil ||
		attrs.KoreaAgeRatingOverride != nil ||
		attrs.GracRatingClassificationNumber != nil ||
		attrs.DeveloperAgeRatingInfoURL != nil
}

// allNoneBoolFlags lists the boolean content descriptor flag names that
// --all-none should default to "false".
var allNoneBoolFlags = []string{
	"dating-and-relationships",
	"shared-location",
	"advertising",
	"gambling",
	"health-or-wellness-topics",
	"loot-box",
	"messaging-and-chat",
	"parental-controls",
	"age-assurance",
	"social-media",
	"social-media-age-restricted",
	"unrestricted-web-access",
	"user-generated-content",
}

// allNoneEnumFlags lists the enum content descriptor flag names that
// --all-none should default to "NONE".
var allNoneEnumFlags = []string{
	"alcohol-tobacco-drug-use",
	"contests",
	"gambling-simulated",
	"guns-or-other-weapons",
	"medical-treatment",
	"profanity-humor",
	"sexual-content-nudity",
	"sexual-content-graphic-nudity",
	"horror-fear",
	"mature-suggestive",
	"violence-cartoon",
	"violence-realistic",
	"violence-realistic-graphic",
}

// applyAllNoneDefaults fills in safe defaults (NONE/false) for any content
// descriptor that was not explicitly provided by the user. Individual flags
// that are already set take priority over the --all-none shortcut.
func applyAllNoneDefaults(values map[string]string) {
	for _, key := range allNoneBoolFlags {
		if strings.TrimSpace(values[key]) == "" {
			values[key] = "false"
		}
	}
	for _, key := range allNoneEnumFlags {
		if strings.TrimSpace(values[key]) == "" {
			values[key] = "NONE"
		}
	}
}

func parseOptionalEnumFlag(name, raw string, allowed []string) (*string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	normalized := strings.ToUpper(raw)
	if slices.Contains(allowed, normalized) {
		return &normalized, nil
	}
	return nil, fmt.Errorf("%s must be one of: %s", name, strings.Join(allowed, ", "))
}
