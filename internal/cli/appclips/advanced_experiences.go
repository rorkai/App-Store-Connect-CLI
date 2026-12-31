package appclips

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

const placeFlagUsage = "Place as a JSON object, or @file:PATH to read it from a file"

type inlineLocalizationFlag []string

func (f *inlineLocalizationFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *inlineLocalizationFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

func parseInlineLocalizations(values []string) ([]asc.AppClipAdvancedExperienceLocalizationCreateAttributes, error) {
	localizations := make([]asc.AppClipAdvancedExperienceLocalizationCreateAttributes, 0, len(values))
	for i, value := range values {
		var localization asc.AppClipAdvancedExperienceLocalizationCreateAttributes
		decoder := json.NewDecoder(strings.NewReader(value))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&localization); err != nil {
			return nil, fmt.Errorf("--inline-localization %d must be a JSON object with language, title, and optional subtitle: %w", i+1, err)
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			return nil, fmt.Errorf("--inline-localization %d must contain exactly one JSON object", i+1)
		}

		language, err := normalizeAppClipLanguage(string(localization.Language))
		if err != nil {
			return nil, fmt.Errorf("--inline-localization %d: %w", i+1, err)
		}
		localization.Language = language
		localization.Title = strings.TrimSpace(localization.Title)
		localization.Subtitle = strings.TrimSpace(localization.Subtitle)
		if localization.Title == "" {
			return nil, fmt.Errorf("--inline-localization %d: title is %w", i+1, inputerror.ErrRequired)
		}
		localizations = append(localizations, localization)
	}
	return localizations, nil
}

// parseAppClipPlace requires exactly one JSON object and returns its bytes
// untouched, leaving the fields for Apple to validate.
func parseAppClipPlace(value string) (json.RawMessage, error) {
	var place json.RawMessage
	decoder := json.NewDecoder(strings.NewReader(value))
	if err := decoder.Decode(&place); err != nil {
		return nil, fmt.Errorf("--place must be a JSON object: %w", err)
	}
	if place[0] != '{' {
		return nil, fmt.Errorf("--place must be a JSON object")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("--place must contain exactly one JSON object")
	}
	return place, nil
}

// newAppClipAdvancedExperiencesCommand returns the advanced experiences command group.
func newAppClipAdvancedExperiencesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "advanced-experiences",
		ShortUsage: "asc app-clips advanced-experiences <subcommand> [flags]",
		ShortHelp:  "Manage App Clip advanced experiences.",
		LongHelp: `Manage App Clip advanced experiences.

Examples:
  asc app-clips advanced-experiences list --app-clip-id "CLIP_ID"
  asc app-clips advanced-experiences create --app-clip-id "CLIP_ID" --link "https://example.com" --default-language EN --is-powered-by --header-image-id "IMAGE_ID" --localization-id "LOCALIZATION_ID"`,
	},
		newAppClipAdvancedExperiencesListCommand(d),
		newAppClipAdvancedExperiencesGetCommand(d),
		newAppClipAdvancedExperiencesCreateCommand(d),
		newAppClipAdvancedExperiencesUpdateCommand(d),
		newAppClipAdvancedExperiencesDeleteCommand(d),
		newAppClipAdvancedExperienceImagesCommand(d),
	)
}

// newAppClipAdvancedExperiencesListCommand lists advanced experiences.
func newAppClipAdvancedExperiencesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	appClipID := shared.BindResourceIDFlag(fs, "app-clip-id", "appClips", "App Clip ID")
	action := fs.String("action", "", "Filter by action(s): OPEN, VIEW, PLAY (comma-separated)")
	status := fs.String("status", "", "Filter by status(es), comma-separated")
	placeStatus := fs.String("place-status", "", "Filter by place status(es), comma-separated")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc app-clips advanced-experiences list --app-clip-id \"CLIP_ID\" [flags]",
		ShortHelp:  "List advanced experiences for an App Clip.",
		LongHelp: `List advanced experiences for an App Clip.

Examples:
  asc app-clips advanced-experiences list --app-clip-id "CLIP_ID"
  asc app-clips advanced-experiences list --app-clip-id "CLIP_ID" --action OPEN`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "app-clips advanced-experiences list", 200, "action", "status", "place-status"); err != nil {
				return err
			}

			appClipValue := strings.TrimSpace(*appClipID)
			if appClipValue == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--app-clip-id")
			}

			actionValues, err := normalizeAppClipActionList(*action)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-clips advanced-experiences list: %w", err))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-clips advanced-experiences list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.AppClipAdvancedExperiencesOption{
				asc.Limit[asc.AppClipAdvancedExperiencesOption](*limit),
				asc.NextURL[asc.AppClipAdvancedExperiencesOption](*next),
				asc.WithAppClipAdvancedExperiencesActions(actionValues),
				asc.WithAppClipAdvancedExperiencesStatuses(shared.SplitCSVUpper(*status)),
				asc.WithAppClipAdvancedExperiencesPlaceStatuses(shared.SplitCSVUpper(*placeStatus)),
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.AppClipAdvancedExperiencesOption](200))
				firstPage, err := client.GetAppClipAdvancedExperiences(requestCtx, appClipValue, paginateOpts...)
				if err != nil {
					if asc.IsNotFound(err) {
						empty := &asc.AppClipAdvancedExperiencesResponse{Data: []asc.Resource[asc.AppClipAdvancedExperienceAttributes]{}}
						return d.PrintOutput(empty, *output.Output, *output.Pretty)
					}
					return fmt.Errorf("app-clips advanced-experiences list: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppClipAdvancedExperiences(ctx, appClipValue, asc.NextURL[asc.AppClipAdvancedExperiencesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("app-clips advanced-experiences list: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppClipAdvancedExperiences(requestCtx, appClipValue, opts...)
			if err != nil {
				if asc.IsNotFound(err) {
					empty := &asc.AppClipAdvancedExperiencesResponse{Data: []asc.Resource[asc.AppClipAdvancedExperienceAttributes]{}}
					return d.PrintOutput(empty, *output.Output, *output.Pretty)
				}
				return fmt.Errorf("app-clips advanced-experiences list: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppClipAdvancedExperiencesGetCommand gets an advanced experience by ID.
func newAppClipAdvancedExperiencesGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "view",
		ShortUsage: "asc app-clips advanced-experiences view --experience-id \"EXP_ID\"",
		ShortHelp:  "View an advanced experience by ID.",
		LongHelp: `View an advanced experience by ID.

Examples:
  asc app-clips advanced-experiences view --experience-id "EXP_ID"`,
		IDFlag:  "experience-id",
		IDUsage: "Advanced experience ID",
		IDType:  "appClipAdvancedExperiences",
		Deps:    d,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppClipAdvancedExperience(ctx, id)
		},
	})
}

// newAppClipAdvancedExperiencesCreateCommand creates an advanced experience.
func newAppClipAdvancedExperiencesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	appClipID := shared.BindResourceIDFlag(fs, "app-clip-id", "appClips", "App Clip ID")
	bundleID := fs.String("bundle-id", "", "App Clip bundle ID (requires --app)")
	link := fs.String("link", "", "Invocation URL (required)")
	defaultLanguage := fs.String("default-language", "", "Default language (e.g., EN)")
	isPoweredBy := fs.Bool("is-powered-by", false, "Powered by your app")
	action := fs.String("action", "", "Action (OPEN, VIEW, PLAY)")
	category := fs.String("category", "", "Business category")
	place := fs.String("place", "", placeFlagUsage)
	headerImageID := shared.BindResourceIDFlag(fs, "header-image-id", "appClipAdvancedExperienceImages", "Header image ID")
	localizationIDs := shared.BindOnceCSVFlag(fs, "localization-id", "Existing localization ID(s), comma-separated")
	var inlineLocalizationJSON inlineLocalizationFlag
	fs.Var(&inlineLocalizationJSON, "inline-localization", "Inline localization as JSON with language, title, and optional subtitle (repeatable)")
	language := fs.String("language", "", "Inline localization language (use with --title)")
	title := fs.String("title", "", "Inline localization title (use with --language)")
	subtitle := fs.String("subtitle", "", "Inline localization subtitle (optional; requires --language and --title)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc app-clips advanced-experiences create --app-clip-id \"CLIP_ID\" --link \"https://example.com\" --default-language EN --is-powered-by --header-image-id \"IMAGE_ID\" (--localization-id \"LOCALIZATION_ID\" | --language EN --title \"TITLE\" | --inline-localization JSON) [flags]",
		ShortHelp:  "Create an advanced experience.",
		LongHelp: `Create an advanced experience.

Upload the header image first with ` + "`asc app-clips advanced-experiences images create --file path/to/image.png`" + `.
Provide existing localization IDs with ` + "`--localization-id`" + `, one inline localization with ` + "`--language`" + ` and ` + "`--title`" + `, or repeat ` + "`--inline-localization`" + ` for multiple JSON localizations. These inputs may be combined.

Examples:
  asc app-clips advanced-experiences create --app-clip-id "CLIP_ID" --link "https://example.com" --default-language EN --is-powered-by --header-image-id "IMAGE_ID" --localization-id "LOCALIZATION_ID"
  asc app-clips advanced-experiences create --app "APP_ID" --bundle-id "com.example.clip" --link "https://example.com" --default-language EN --is-powered-by --header-image-id "IMAGE_ID" --language EN --title "Order ahead" --subtitle "Ready when you arrive"
  asc app-clips advanced-experiences create --app-clip-id "CLIP_ID" --link "https://example.com" --default-language EN --is-powered-by --header-image-id "IMAGE_ID" --inline-localization '{"language":"EN","title":"Order ahead"}' --inline-localization '{"language":"FR","title":"Commander"}'
  asc app-clips advanced-experiences create --app-clip-id "CLIP_ID" --link "https://example.com" --default-language EN --is-powered-by --header-image-id "IMAGE_ID" --language EN --title "Order ahead" --place @file:place.json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			linkValue := strings.TrimSpace(*link)
			if linkValue == "" {
				return d.RequiredFlag("--link")
			}

			if strings.TrimSpace(*defaultLanguage) == "" {
				return d.RequiredFlag("--default-language")
			}

			langValue, err := normalizeAppClipLanguage(*defaultLanguage)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-clips advanced-experiences create: %w", err))
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})
			if !visited["is-powered-by"] {
				return d.RequiredFlag("--is-powered-by")
			}

			headerImageValue := strings.TrimSpace(*headerImageID)
			if headerImageValue == "" {
				return d.RequiredFlag("--header-image-id")
			}

			localizationValues := shared.SplitCSV(localizationIDs.String())
			languageValue := strings.TrimSpace(*language)
			titleValue := strings.TrimSpace(*title)
			subtitleValue := strings.TrimSpace(*subtitle)
			if titleValue != "" && languageValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --language is required when --title is set")
				return shared.MissingRequiredUsageError("--language")
			}
			if languageValue != "" && titleValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --title is required when --language is set")
				return shared.MissingRequiredUsageError("--title")
			}
			if subtitleValue != "" && (languageValue == "" || titleValue == "") {
				fmt.Fprintln(d.IO.ErrOut, "Error: --language and --title are required when --subtitle is set")
				return shared.MissingRequiredUsageError("")
			}

			inlineLocalizations, err := parseInlineLocalizations(inlineLocalizationJSON)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-clips advanced-experiences create: %w", err))
			}
			if languageValue != "" && titleValue != "" {
				parsedLanguage, err := normalizeAppClipLanguage(languageValue)
				if err != nil {
					return d.UsageErr(fmt.Errorf("app-clips advanced-experiences create: %w", err))
				}
				inlineLocalizations = append(inlineLocalizations, asc.AppClipAdvancedExperienceLocalizationCreateAttributes{
					Language: parsedLanguage,
					Title:    titleValue,
					Subtitle: subtitleValue,
				})
			}
			if len(localizationValues) == 0 && len(inlineLocalizations) == 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: provide --localization-id, --inline-localization, or both --language and --title")
				return shared.MissingRequiredUsageError("")
			}

			var actionValue *asc.AppClipAction
			if strings.TrimSpace(*action) != "" {
				parsed, err := normalizeAppClipAction(*action)
				if err != nil {
					return d.UsageErr(fmt.Errorf("app-clips advanced-experiences create: %w", err))
				}
				actionValue = &parsed
			}

			var categoryValue *asc.AppClipAdvancedExperienceBusinessCategory
			if strings.TrimSpace(*category) != "" {
				parsed, err := normalizeAppClipBusinessCategory(*category)
				if err != nil {
					return d.UsageErr(fmt.Errorf("app-clips advanced-experiences create: %w", err))
				}
				categoryValue = &parsed
			}

			var placeValue json.RawMessage
			if visited["place"] {
				placeValue, err = parseAppClipPlace(*place)
				if err != nil {
					return d.UsageErr(fmt.Errorf("app-clips advanced-experiences create: %w", err))
				}
			}

			appClipValue := strings.TrimSpace(*appClipID)
			bundleValue := strings.TrimSpace(*bundleID)
			if appClipValue == "" && bundleValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app-clip-id or --bundle-id is required")
				return shared.MissingRequiredUsageError("")
			}
			if appClipValue != "" && bundleValue != "" {
				return d.InvalidUsageError("--app-clip-id and --bundle-id are mutually exclusive")
			}
			appSelector := d.ResolveAppSelector(*appID)
			appValue := strings.TrimSpace(appSelector.Value)
			if appClipValue == "" && appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required with --bundle-id")
				return shared.MissingRequiredUsageError("--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-clips advanced-experiences create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if appValue != "" {
				appValue, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
				if err != nil {
					return fmt.Errorf("app-clips advanced-experiences create: failed to resolve app %q: %w", appSelector.Value, err)
				}
			}

			appClipValue, err = resolveAppClipID(requestCtx, client, appValue, appClipValue, bundleValue)
			if err != nil {
				return fmt.Errorf("app-clips advanced-experiences create: %w", err)
			}

			attrs := asc.AppClipAdvancedExperienceCreateAttributes{
				Link:             linkValue,
				DefaultLanguage:  langValue,
				IsPoweredBy:      *isPoweredBy,
				Action:           actionValue,
				BusinessCategory: categoryValue,
				Place:            placeValue,
			}

			resp, err := client.CreateAppClipAdvancedExperience(requestCtx, appClipValue, attrs, headerImageValue, localizationValues, inlineLocalizations)
			if err != nil {
				return fmt.Errorf("app-clips advanced-experiences create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppClipAdvancedExperiencesUpdateCommand updates an advanced experience.
func newAppClipAdvancedExperiencesUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("update", flag.ExitOnError)

	experienceID := shared.BindResourceIDFlag(fs, "experience-id", "appClipAdvancedExperiences", "Advanced experience ID")
	appClipID := shared.BindResourceIDFlag(fs, "app-clip-id", "appClips", "App Clip ID")
	action := fs.String("action", "", "Action (OPEN, VIEW, PLAY)")
	category := fs.String("category", "", "Business category")
	place := fs.String("place", "", placeFlagUsage)
	defaultLanguage := fs.String("default-language", "", "Default language (e.g., EN)")
	isPoweredBy := fs.Bool("is-powered-by", false, "Powered by your app")
	removed := fs.Bool("removed", false, "Mark the experience as removed (requires --confirm)")
	confirm := fs.Bool("confirm", false, "Confirm removal (required with --removed)")
	headerImageID := shared.BindResourceIDFlag(fs, "header-image-id", "appClipAdvancedExperienceImages", "Header image ID")
	localizationIDs := shared.BindOnceCSVFlag(fs, "localization-id", "Localization ID(s), comma-separated")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc app-clips advanced-experiences update --experience-id \"EXP_ID\" [flags]",
		ShortHelp:  "Update an advanced experience.",
		LongHelp: `Update an advanced experience.

Examples:
  asc app-clips advanced-experiences update --experience-id "EXP_ID" --action VIEW
  asc app-clips advanced-experiences update --experience-id "EXP_ID" --category FOOD_AND_DRINK
  asc app-clips advanced-experiences update --experience-id "EXP_ID" --place '{"placeId":"PLACE_ID","mapAction":"RESTAURANT_ORDER_FOOD"}'
  asc app-clips advanced-experiences update --experience-id "EXP_ID" --place @file:place.json
  asc app-clips advanced-experiences update --experience-id "EXP_ID" --removed --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			experienceValue := strings.TrimSpace(*experienceID)
			if experienceValue == "" {
				return d.RequiredFlag("--experience-id")
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})

			hasUpdate := visited["action"] || visited["category"] || visited["place"] || visited["default-language"] || visited["is-powered-by"] || visited["removed"] || visited["header-image-id"] || visited["localization-id"] || visited["app-clip-id"]
			if !hasUpdate {
				return d.UpdateFlagRequired(fs, appClipID, action, category, place, defaultLanguage, isPoweredBy, removed, headerImageID, localizationIDs)
			}

			var attrs *asc.AppClipAdvancedExperienceUpdateAttributes
			if visited["action"] || visited["category"] || visited["place"] || visited["default-language"] || visited["is-powered-by"] || visited["removed"] {
				update := asc.AppClipAdvancedExperienceUpdateAttributes{}
				if visited["action"] {
					parsed, err := normalizeAppClipAction(*action)
					if err != nil {
						return d.UsageErr(fmt.Errorf("app-clips advanced-experiences update: %w", err))
					}
					update.Action = &parsed
				}
				if visited["category"] {
					parsed, err := normalizeAppClipBusinessCategory(*category)
					if err != nil {
						return d.UsageErr(fmt.Errorf("app-clips advanced-experiences update: %w", err))
					}
					update.BusinessCategory = &parsed
				}
				if visited["place"] {
					parsed, err := parseAppClipPlace(*place)
					if err != nil {
						return d.UsageErr(fmt.Errorf("app-clips advanced-experiences update: %w", err))
					}
					update.Place = parsed
				}
				if visited["default-language"] {
					parsed, err := normalizeAppClipLanguage(*defaultLanguage)
					if err != nil {
						return d.UsageErr(fmt.Errorf("app-clips advanced-experiences update: %w", err))
					}
					update.DefaultLanguage = &parsed
				}
				if visited["is-powered-by"] {
					value := *isPoweredBy
					update.IsPoweredBy = &value
				}
				if visited["removed"] {
					value := *removed
					update.Removed = &value
				}
				attrs = &update
			}
			if *confirm && !*removed {
				return d.UsageError("--confirm requires --removed")
			}
			if *removed && !*confirm {
				fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required with --removed")
				return shared.MissingRequiredUsageError("--confirm")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-clips advanced-experiences update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.UpdateAppClipAdvancedExperience(requestCtx, experienceValue, attrs, *appClipID, *headerImageID, shared.SplitCSV(localizationIDs.String()))
			if err != nil {
				return fmt.Errorf("app-clips advanced-experiences update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppClipAdvancedExperiencesDeleteCommand deletes an advanced experience.
func newAppClipAdvancedExperiencesDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Name:       "delete",
		ShortUsage: "asc app-clips advanced-experiences delete --experience-id \"EXP_ID\" --confirm",
		ShortHelp:  "Remove an advanced experience.",
		LongHelp: `Remove an advanced experience by setting its removed attribute to true.

Examples:
  asc app-clips advanced-experiences delete --experience-id "EXP_ID" --confirm`,
		IDFlag:            "experience-id",
		IDUsage:           "Advanced experience ID",
		IDType:            "appClipAdvancedExperiences",
		ConfirmUsage:      "Confirm removal",
		DeleteErrorPrefix: "app-clips advanced-experiences delete: failed to remove",
		Deps:              d,
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteAppClipAdvancedExperience(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AppClipAdvancedExperienceRemoveResult{ID: id, Removed: true}
		},
	})
}
