package localizations

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// LocalizationsViewCommand returns the view localizations subcommand.
func newLocalizationsViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("view", flag.ExitOnError)

	localizationID := fs.String("id", "", "Localization resource ID")
	locType := fs.String("type", shared.LocalizationTypeVersion, "Localization type: version (default) or app-info")
	fields := fs.String("fields", "", "Fields to return, comma-separated. version: "+strings.Join(versionLocalizationFieldList(), ", ")+"; app-info: "+strings.Join(appInfoLocalizationFieldList(), ", "))
	include := shared.BindLocalizationIncludeFlags(fs, "Include related resources for version localizations", versionLocalizationIncludeList())
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc localizations view --id LOCALIZATION_ID [flags]",
		ShortHelp:  "View one localization by ID.",
		LongHelp: `View one App Store version or app info localization by ID.

JSON output is App Store Connect's response, unmodified.

Examples:
  asc localizations view --id "LOCALIZATION_ID"
  asc localizations view --id "LOCALIZATION_ID" --fields "description,whatsNew"
  asc localizations view --id "LOCALIZATION_ID" --include placements --placements-limit 50
  asc localizations view --type app-info --id "LOCALIZATION_ID" --fields "name,subtitle"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			normalizedType, err := shared.NormalizeLocalizationType(*locType)
			if err != nil {
				return d.UsageError(err.Error())
			}
			resourceType, allowedFields := "appStoreVersionLocalizations", versionLocalizationFieldList()
			if normalizedType == shared.LocalizationTypeAppInfo {
				resourceType, allowedFields = "appInfoLocalizations", appInfoLocalizationFieldList()
			}
			fieldValues, err := shared.NormalizeSelection(*fields, allowedFields, "--fields")
			if err != nil {
				return d.UsageError(err.Error())
			}
			fieldsProvided := shared.FlagProvided(fs, "fields")
			if fieldsProvided && len(fieldValues) == 0 {
				return d.UsageError("--fields must not be empty")
			}
			if include.Provided() && normalizedType != shared.LocalizationTypeVersion {
				return d.UsageError("--include requires --type version")
			}
			includeValues, placementsLimit, err := include.ResolveWith(d)
			if err != nil {
				return err
			}
			id := strings.TrimSpace(*localizationID)
			if id == "" {
				return d.RequiredFlag("--id")
			}

			path := "/v1/" + resourceType + "/" + url.PathEscape(id)
			query := url.Values{}
			if len(fieldValues) > 0 {
				query.Set("fields["+resourceType+"]", strings.Join(fieldValues, ","))
			}
			if len(includeValues) > 0 {
				query.Set("include", strings.Join(includeValues, ","))
			}
			if placementsLimit > 0 {
				query.Set("limit[placements]", strconv.Itoa(placementsLimit))
			}
			if len(query) > 0 {
				path += "?" + query.Encode()
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("localizations view: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			response, err := client.RawRequest(requestCtx, "GET", path, nil)
			if err != nil {
				return shared.WithNotFoundRecovery(
					fmt.Errorf("localizations view: %w", err),
					"--id",
					localizationViewNotFoundHint(normalizedType),
				)
			}

			render := func(write func(io.Writer, []string, [][]string) error) func() error {
				return func() error {
					headers, rows, err := localizationViewRows(response)
					if err != nil {
						return fmt.Errorf("localizations view: %w", err)
					}
					return write(d.IO.Out, headers, rows)
				}
			}
			return d.PrintOutputWithRenderers(json.RawMessage(response), *output.Output, *output.Pretty, render(asc.WriteTableTo), render(asc.WriteMarkdownTo))
		},
	}
}

// localizationViewRows lists the ID, every attribute, and every relationship
// Apple returned, so table and markdown output show exactly the fields a
// --fields request asked for. A relationship shows its linked IDs when the
// response carries linkage, otherwise its related link.
func localizationViewRows(response []byte) ([]string, [][]string, error) {
	var envelope struct {
		Data struct {
			ID            string                     `json:"id"`
			Attributes    map[string]json.RawMessage `json:"attributes"`
			Relationships map[string]struct {
				Data  json.RawMessage `json:"data"`
				Links struct {
					Related string `json:"related"`
				} `json:"links"`
			} `json:"relationships"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response, &envelope); err != nil {
		return nil, nil, fmt.Errorf("failed to parse response: %w", err)
	}
	values := make(map[string]string, len(envelope.Data.Attributes)+len(envelope.Data.Relationships))
	for key, raw := range envelope.Data.Attributes {
		value := string(raw)
		var text string
		if json.Unmarshal(raw, &text) == nil {
			value = text
		} else if value == "null" {
			value = ""
		}
		values[key] = value
	}
	for key, relationship := range envelope.Data.Relationships {
		var one struct {
			ID string `json:"id"`
		}
		var many []struct {
			ID string `json:"id"`
		}
		switch {
		case json.Unmarshal(relationship.Data, &many) == nil && many != nil:
			ids := make([]string, 0, len(many))
			for _, item := range many {
				ids = append(ids, item.ID)
			}
			values[key] = strings.Join(ids, ", ")
		case json.Unmarshal(relationship.Data, &one) == nil && one.ID != "":
			values[key] = one.ID
		default:
			values[key] = relationship.Links.Related
		}
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	rows := [][]string{{"id", envelope.Data.ID}}
	for _, key := range keys {
		rows = append(rows, []string{key, values[key]})
	}
	return []string{"Field", "Value"}, rows, nil
}

// versionLocalizationFieldList reports the fields[appStoreVersionLocalizations]
// values the single-resource endpoint accepts.
func versionLocalizationFieldList() []string {
	return []string{"description", "locale", "keywords", "marketingUrl", "promotionalText", "supportUrl", "whatsNew", "appStoreVersion", "appScreenshotSets", "appPreviewSets", "searchKeywords", "placements"}
}

// appInfoLocalizationFieldList reports the fields[appInfoLocalizations] values
// the single-resource endpoint accepts.
func appInfoLocalizationFieldList() []string {
	return []string{"locale", "name", "subtitle", "privacyPolicyUrl", "privacyChoicesUrl", "privacyPolicyText", "appInfo"}
}

func localizationViewNotFoundHint(locType string) shared.JSONHint {
	if locType == shared.LocalizationTypeAppInfo {
		return "--id takes an app-info localization ID (not an app ID, app-info ID, or version ID). Find it with asc localizations list --app APP_ID --type app-info --output json and pass data[].id."
	}
	return "--id takes an App Store version localization ID (not a version ID, app ID, or locale code). Find it with asc localizations list --app APP_ID --version VERSION --output json (or --version VERSION_ID) and pass data[].id. For app-info localizations, pass --type app-info."
}
