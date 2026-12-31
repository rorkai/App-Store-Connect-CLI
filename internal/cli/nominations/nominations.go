package nominations

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewNominationsCommand returns the nominations command with subcommands.
func NewNominationsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "nominations",
		ShortUsage: "asc nominations <subcommand> [flags]",
		ShortHelp:  "Manage featuring nominations.",
		LongHelp: `Manage featuring nominations.

Examples:
  asc nominations list --status DRAFT
  asc nominations view --id "NOMINATION_ID"
  asc nominations create --app "APP_ID" --name "Launch" --type APP_LAUNCH --description "New launch" --submitted=false --publish-start-date "2026-02-01T08:00:00Z"
  asc nominations update --id "NOMINATION_ID" --submitted=false --notes "Updated notes"
  asc nominations delete --id "NOMINATION_ID" --confirm`,
	},
		newNominationsListCommand(d),
		newNominationsGetCommand(d),
		newNominationsCreateCommand(d),
		newNominationsUpdateCommand(d),
		newNominationsDeleteCommand(d),
	)
}

// newNominationsListCommand returns the nominations list subcommand.
func newNominationsListCommand(d *shared.Deps) *ffcli.Command {
	var (
		appIDs, sort                                                  *string
		inAppEventsLimit, relatedAppsLimit, supportedTerritoriesLimit *int
		statusValues, typeValues, fieldsValue, includeValues          []string
		included                                                      asc.IncludedFields
	)

	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		FlagSetName: "nominations list",
		Name:        "list",
		ShortUsage:  "asc nominations list [flags]",
		ShortHelp:   "List featuring nominations.",
		LongHelp: `List featuring nominations.

Apple returns one status per request. Without --status, or with several, every
page of each status is read and printed as one list, grouped by status; --sort
and --limit then need --status with one value.

Examples:
  asc nominations list
  asc nominations list --status DRAFT
  asc nominations list --status DRAFT --type APP_LAUNCH
  asc nominations list --app "APP_ID" --status SUBMITTED --output table
  asc nominations list --status DRAFT --include relatedApps --related-apps-limit 10`,
		TopLevel:             true,
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		NextConflicts:        []string{"app", "status", "type", "sort", "fields", "include", "in-app-events-limit", "related-apps-limit", "supported-territories-limit"},
		Deps:                 d,
		Flags: func(fs *flag.FlagSet) func() error {
			next, limit := fs.Lookup("next").Value, fs.Lookup("limit").Value
			appIDs = fs.String("app", "", "Filter by related app(s), comma-separated: app ID, exact bundle ID, or exact app name")
			status := fs.String("status", "", "Filter by status(es), comma-separated (default: every status): "+strings.Join(nominationStateList(), ", "))
			nomType := fs.String("type", "", "Filter by type(s), comma-separated: "+strings.Join(nominationTypeList(), ", "))
			sort = fs.String("sort", "", "Sort by: "+strings.Join(nominationSortList(), ", "))
			fields := fs.String("fields", "", "Fields to include: "+strings.Join(nominationFieldsList(), ", "))
			include := fs.String("include", "", "Include related resources: "+strings.Join(nominationIncludeList(), ", "))
			includedFields := shared.BindIncludedFieldFlags(fs, nominationIncludedResources)
			inAppEventsLimit = fs.Int("in-app-events-limit", 0, "Maximum included in-app events (1-50)")
			relatedAppsLimit = fs.Int("related-apps-limit", 0, "Maximum included related apps (1-50)")
			supportedTerritoriesLimit = fs.Int("supported-territories-limit", 0, "Maximum included supported territories (1-200)")
			return func() error {
				if err := shared.ValidateSort(*sort, nominationSortList()...); err != nil {
					return d.UsageErr(fmt.Errorf("nominations list: %w", err))
				}
				if *inAppEventsLimit != 0 && (*inAppEventsLimit < 1 || *inAppEventsLimit > 50) {
					return d.InvalidUsageError("nominations list: --in-app-events-limit must be between 1 and 50")
				}
				if *relatedAppsLimit != 0 && (*relatedAppsLimit < 1 || *relatedAppsLimit > 50) {
					return d.InvalidUsageError("nominations list: --related-apps-limit must be between 1 and 50")
				}
				if *supportedTerritoriesLimit != 0 && (*supportedTerritoriesLimit < 1 || *supportedTerritoriesLimit > 200) {
					return d.InvalidUsageError("nominations list: --supported-territories-limit must be between 1 and 200")
				}

				selected, err := shared.NormalizeSelection(strings.ToUpper(*status), nominationStateList(), "--status")
				if err != nil {
					return d.UsageErr(fmt.Errorf("nominations list: %w", err))
				}
				everyStatus := len(selected) == 0 && strings.TrimSpace(next.String()) == ""
				statusValues = slices.DeleteFunc(nominationStateList(), func(state string) bool {
					return !everyStatus && !slices.Contains(selected, state)
				})
				if len(statusValues) > 1 {
					if strings.TrimSpace(*sort) != "" {
						return shared.WithDiagnostic(d.InvalidUsageError("nominations list: --sort requires --status with one value"), shared.DiagnosticConflictingInput, "--sort")
					}
					if limit.String() != "0" {
						return shared.WithDiagnostic(d.InvalidUsageError("nominations list: --limit requires --status with one value"), shared.DiagnosticConflictingInput, "--limit")
					}
				}

				typeValues, err = shared.NormalizeSelection(strings.ToUpper(*nomType), nominationTypeList(), "--type")
				if err != nil {
					return d.UsageErr(fmt.Errorf("nominations list: %w", err))
				}

				fieldsValue, err = shared.NormalizeSelection(*fields, nominationFieldsList(), "--fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("nominations list: %w", err))
				}

				includeValues, err = shared.NormalizeSelection(*include, nominationIncludeList(), "--include")
				if err != nil {
					return d.UsageErr(fmt.Errorf("nominations list: %w", err))
				}
				included, err = includedFields.ResolveWith(d, "nominations list", next.String(), includeValues)
				if err != nil {
					return err
				}

				if *inAppEventsLimit != 0 && !shared.HasInclude(includeValues, "inAppEvents") {
					fmt.Fprintf(d.IO.ErrOut, "Error: --in-app-events-limit requires --include inAppEvents\n\n")
					return flag.ErrHelp
				}
				if *relatedAppsLimit != 0 && !shared.HasInclude(includeValues, "relatedApps") {
					fmt.Fprintf(d.IO.ErrOut, "Error: --related-apps-limit requires --include relatedApps\n\n")
					return flag.ErrHelp
				}
				if *supportedTerritoriesLimit != 0 && !shared.HasInclude(includeValues, "supportedTerritories") {
					fmt.Fprintf(d.IO.ErrOut, "Error: --supported-territories-limit requires --include supportedTerritories\n\n")
					return flag.ErrHelp
				}
				return nil
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, _ string, limit int, next string) (asc.PaginatedResponse, error) {
			relatedApps := shared.SplitCSV(*appIDs)
			if strings.TrimSpace(next) == "" {
				var err error
				if relatedApps, err = resolveNominationApps(ctx, client, shared.AppSelectorFromFlag, relatedApps); err != nil {
					return nil, err
				}
			}
			opts := []asc.NominationsOption{
				asc.WithNominationsTypes(typeValues),
				asc.WithNominationsRelatedApps(relatedApps),
				asc.WithIncludedFields[asc.NominationsOption](included),
			}
			if strings.TrimSpace(*sort) != "" {
				opts = append(opts, asc.WithNominationsSort(*sort))
			}
			if len(fieldsValue) > 0 {
				opts = append(opts, asc.WithNominationsFields(fieldsValue))
			}
			if len(includeValues) > 0 {
				opts = append(opts, asc.WithNominationsInclude(includeValues))
			}
			if *inAppEventsLimit > 0 {
				opts = append(opts, asc.WithNominationsInAppEventsLimit(*inAppEventsLimit))
			}
			if *relatedAppsLimit > 0 {
				opts = append(opts, asc.WithNominationsRelatedAppsLimit(*relatedAppsLimit))
			}
			if *supportedTerritoriesLimit > 0 {
				opts = append(opts, asc.WithNominationsSupportedTerritoriesLimit(*supportedTerritoriesLimit))
			}
			fetch := func(states []string, limit int, next string) (*asc.NominationsResponse, error) {
				return client.GetNominations(ctx, append(slices.Clone(opts),
					asc.WithNominationsStates(states),
					asc.Limit[asc.NominationsOption](limit),
					asc.NextURL[asc.NominationsOption](next),
				)...)
			}
			if len(statusValues) > 1 {
				return fetchNominationsOfEveryStatus(ctx, statusValues, fetch)
			}
			return fetch(statusValues, limit, next)
		},
	})
}

// newNominationsGetCommand returns the nominations view subcommand.
func newNominationsGetCommand(d *shared.Deps) *ffcli.Command {
	var (
		inAppEventsLimit, relatedAppsLimit, supportedTerritoriesLimit *int
		fieldsValue, includeValues                                    []string
		included                                                      asc.IncludedFields
	)

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "nominations view",
		Name:        "view",
		ShortUsage:  "asc nominations view --id NOMINATION_ID [flags]",
		ShortHelp:   "View a featuring nomination by ID.",
		LongHelp: `View a featuring nomination by ID.

Examples:
  asc nominations view --id "NOMINATION_ID"
  asc nominations view --id "NOMINATION_ID" --include relatedApps`,
		IDUsage: "Nomination ID (required)",
		IDType:  "nominations",
		Flags: func(fs *flag.FlagSet) func() error {
			fields := fs.String("fields", "", "Fields to include: "+strings.Join(nominationFieldsList(), ", "))
			include := fs.String("include", "", "Include related resources: "+strings.Join(nominationIncludeList(), ", "))
			includedFields := shared.BindIncludedFieldFlags(fs, nominationIncludedResources)
			inAppEventsLimit = fs.Int("in-app-events-limit", 0, "Maximum included in-app events (1-50)")
			relatedAppsLimit = fs.Int("related-apps-limit", 0, "Maximum included related apps (1-50)")
			supportedTerritoriesLimit = fs.Int("supported-territories-limit", 0, "Maximum included supported territories (1-200)")
			return func() (err error) {
				if *inAppEventsLimit != 0 && (*inAppEventsLimit < 1 || *inAppEventsLimit > 50) {
					return d.InvalidUsageError("nominations view: --in-app-events-limit must be between 1 and 50")
				}
				if *relatedAppsLimit != 0 && (*relatedAppsLimit < 1 || *relatedAppsLimit > 50) {
					return d.InvalidUsageError("nominations view: --related-apps-limit must be between 1 and 50")
				}
				if *supportedTerritoriesLimit != 0 && (*supportedTerritoriesLimit < 1 || *supportedTerritoriesLimit > 200) {
					return d.InvalidUsageError("nominations view: --supported-territories-limit must be between 1 and 200")
				}
				if fieldsValue, err = shared.NormalizeSelection(*fields, nominationFieldsList(), "--fields"); err != nil {
					return d.UsageErr(fmt.Errorf("nominations view: %w", err))
				}
				if includeValues, err = shared.NormalizeSelection(*include, nominationIncludeList(), "--include"); err != nil {
					return d.UsageErr(fmt.Errorf("nominations view: %w", err))
				}
				if included, err = includedFields.ResolveWith(d, "nominations view", "", includeValues); err != nil {
					return err
				}
				if *inAppEventsLimit != 0 && !shared.HasInclude(includeValues, "inAppEvents") {
					fmt.Fprintf(d.IO.ErrOut, "Error: --in-app-events-limit requires --include inAppEvents\n\n")
					return flag.ErrHelp
				}
				if *relatedAppsLimit != 0 && !shared.HasInclude(includeValues, "relatedApps") {
					fmt.Fprintf(d.IO.ErrOut, "Error: --related-apps-limit requires --include relatedApps\n\n")
					return flag.ErrHelp
				}
				if *supportedTerritoriesLimit != 0 && !shared.HasInclude(includeValues, "supportedTerritories") {
					fmt.Fprintf(d.IO.ErrOut, "Error: --supported-territories-limit requires --include supportedTerritories\n\n")
					return flag.ErrHelp
				}
				return nil
			}
		},
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			opts := []asc.NominationsOption{asc.WithIncludedFields[asc.NominationsOption](included)}
			if len(fieldsValue) > 0 {
				opts = append(opts, asc.WithNominationsFields(fieldsValue))
			}
			if len(includeValues) > 0 {
				opts = append(opts, asc.WithNominationsInclude(includeValues))
			}
			if *inAppEventsLimit > 0 {
				opts = append(opts, asc.WithNominationsInAppEventsLimit(*inAppEventsLimit))
			}
			if *relatedAppsLimit > 0 {
				opts = append(opts, asc.WithNominationsRelatedAppsLimit(*relatedAppsLimit))
			}
			if *supportedTerritoriesLimit > 0 {
				opts = append(opts, asc.WithNominationsSupportedTerritoriesLimit(*supportedTerritoriesLimit))
			}
			return client.GetNomination(ctx, id, opts...)
		},
	})
}

const nominationNameMaxLength = 60

func validateNominationName(d *shared.Deps, name string) error {
	if length := utf8.RuneCountInString(name); length > nominationNameMaxLength {
		err := d.InvalidUsageErrorf("--name must be at most %d characters (got %d)", nominationNameMaxLength, length)
		return shared.WithMaxLengthDiagnostic(err, "--name", nominationNameMaxLength)
	}
	return nil
}

// newNominationsCreateCommand returns the nominations create subcommand.
func newNominationsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("nominations create", flag.ExitOnError)

	appID := shared.BindOnceCSVFlag(fs, "app", "Related app(s), comma-separated: app ID, exact bundle ID, or exact app name (or ASC_APP_ID)")
	name := fs.String("name", "", "Nomination name, up to 60 characters (required)")
	nomType := fs.String("type", "", "Nomination type (required): "+strings.Join(nominationTypeList(), ", "))
	description := fs.String("description", "", "Nomination description (required)")
	submitted := fs.Bool("submitted", false, "Submit nomination now (true/false)")
	publishStartDate := fs.String("publish-start-date", "", "Publish start date (RFC3339, required)")
	publishEndDate := fs.String("publish-end-date", "", "Publish end date (RFC3339)")
	deviceFamilies := shared.BindOnceCSVFlag(fs, "device-families", "Device families, comma-separated: "+strings.Join(nominationDeviceFamilyList(), ", "))
	locales := shared.BindOnceCSVFlag(fs, "locales", "Locales, comma-separated (for example en-US,ja)")
	supplementalMaterialsURIs := shared.BindOnceCSVFlag(fs, "supplemental-materials-uris", "Supplemental material URIs, comma-separated")
	hasInAppEvents := fs.Bool("has-in-app-events", false, "Indicate in-app events are included")
	launchInSelectMarketsFirst := fs.Bool("launch-in-select-markets-first", false, "Launch in select markets first")
	notes := fs.String("notes", "", "Internal notes")
	preOrderEnabled := fs.Bool("pre-order-enabled", false, "Enable pre-order")
	inAppEvents := shared.BindOnceCSVFlag(fs, "in-app-events", "In-app event IDs, comma-separated")
	supportedTerritories := shared.BindOnceCSVFlag(fs, "supported-territories", "Supported territories, comma-separated (accepts alpha-2, alpha-3, or exact English country names)")
	shared.AllowBlankFlags(fs, "notes")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc nominations create --app APP_ID --name NAME --type TYPE --description DESC --submitted [true|false] --publish-start-date RFC3339 [flags]",
		ShortHelp:  "Create a featuring nomination.",
		LongHelp: `Create a featuring nomination.

Examples:
  asc nominations create --app "APP_ID" --name "Launch" --type APP_LAUNCH --description "New launch" --submitted=false --publish-start-date "2026-02-01T08:00:00Z"
  asc nominations create --app "APP_ID" --name "Update" --type APP_ENHANCEMENTS --description "Major update" --submitted=true --publish-start-date "2026-03-01T08:00:00Z" --publish-end-date "2026-04-01T08:00:00Z"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})

			appSelector := d.ResolveAppSelector(appID.String())
			relatedApps := shared.SplitCSV(appSelector.Value)
			if len(relatedApps) == 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			trimmedName := strings.TrimSpace(*name)
			if trimmedName == "" {
				return d.RequiredFlag("--name")
			}
			if err := validateNominationName(d, trimmedName); err != nil {
				return err
			}

			trimmedDescription := strings.TrimSpace(*description)
			if trimmedDescription == "" {
				return d.RequiredFlag("--description")
			}

			if !visited["submitted"] {
				return d.RequiredFlag("--submitted")
			}

			if strings.TrimSpace(*nomType) == "" {
				return d.RequiredFlag("--type")
			}

			normalizedType, err := normalizeNominationType(*nomType)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return shared.HelpErrorFor(err)
			}

			normalizedPublishStart, err := normalizeNominationPublishDate("--publish-start-date", *publishStartDate, true)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return shared.HelpErrorFor(err)
			}

			deviceFamilyValues, err := shared.NormalizeSelection(strings.ToUpper(deviceFamilies.String()), nominationDeviceFamilyList(), "--device-families")
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return flag.ErrHelp
			}

			normalizedPublishEnd, err := normalizeNominationPublishDate("--publish-end-date", *publishEndDate, false)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return shared.HelpErrorFor(err)
			}
			if err := shared.ValidateEndNotBeforeStart("--publish-start-date", normalizedPublishStart, "--publish-end-date", normalizedPublishEnd); err != nil {
				return d.UsageErr(err)
			}

			localeValues, err := normalizeNominationLocales(locales.String())
			if err != nil {
				return d.UsageErr(err)
			}
			territoryIDs, err := normalizeNominationTerritories(supportedTerritories.String())
			if err != nil {
				return d.UsageErr(err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("nominations create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			relatedApps, err = resolveNominationApps(requestCtx, client, appSelector.Source, relatedApps)
			if err != nil {
				return fmt.Errorf("nominations create: %w", err)
			}

			attrs := asc.NominationCreateAttributes{
				Name:             trimmedName,
				Type:             asc.NominationType(normalizedType),
				Description:      trimmedDescription,
				Submitted:        *submitted,
				PublishStartDate: normalizedPublishStart,
			}
			if normalizedPublishEnd != "" {
				attrs.PublishEndDate = &normalizedPublishEnd
			}
			if len(deviceFamilyValues) > 0 {
				attrs.DeviceFamilies = normalizeNominationDeviceFamilyAttributes(deviceFamilyValues)
			}
			if len(localeValues) > 0 {
				attrs.Locales = localeValues
			}
			if supplementalValue := shared.SplitCSV(supplementalMaterialsURIs.String()); len(supplementalValue) > 0 {
				attrs.SupplementalMaterialsURIs = supplementalValue
			}
			if visited["has-in-app-events"] {
				value := *hasInAppEvents
				attrs.HasInAppEvents = &value
			}
			if visited["launch-in-select-markets-first"] {
				value := *launchInSelectMarketsFirst
				attrs.LaunchInSelectMarketsFirst = &value
			}
			if visited["notes"] {
				value := strings.TrimSpace(*notes)
				attrs.Notes = &value
			}
			if visited["pre-order-enabled"] {
				value := *preOrderEnabled
				attrs.PreOrderEnabled = &value
			}

			relationships := asc.NominationRelationships{
				RelatedApps: buildNominationRelationshipList(asc.ResourceTypeApps, relatedApps),
			}
			if inAppEventIDs := shared.SplitCSV(inAppEvents.String()); len(inAppEventIDs) > 0 {
				relationships.InAppEvents = buildNominationRelationshipList(asc.ResourceTypeAppEvents, inAppEventIDs)
			}
			if len(territoryIDs) > 0 {
				relationships.SupportedTerritories = buildNominationRelationshipList(asc.ResourceTypeTerritories, territoryIDs)
			}

			resp, err := client.CreateNomination(requestCtx, attrs, relationships)
			if err != nil {
				return fmt.Errorf("nominations create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newNominationsUpdateCommand returns the nominations update subcommand.
func newNominationsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("nominations update", flag.ExitOnError)

	nominationID := shared.BindResourceIDFlag(fs, "id", "nominations", "Nomination ID (required)")
	name := fs.String("name", "", "Nomination name, up to 60 characters")
	nomType := fs.String("type", "", "Nomination type: "+strings.Join(nominationTypeList(), ", "))
	description := fs.String("description", "", "Nomination description")
	submitted := fs.Bool("submitted", false, "Submit nomination now (true/false)")
	archived := fs.Bool("archived", false, "Archive nomination (true/false)")
	publishStartDate := fs.String("publish-start-date", "", "Publish start date (RFC3339)")
	publishEndDate := fs.String("publish-end-date", "", "Publish end date (RFC3339)")
	deviceFamilies := shared.BindOnceCSVFlag(fs, "device-families", "Device families, comma-separated: "+strings.Join(nominationDeviceFamilyList(), ", "))
	locales := shared.BindOnceCSVFlag(fs, "locales", "Locales, comma-separated (for example en-US,ja)")
	supplementalMaterialsURIs := shared.BindOnceCSVFlag(fs, "supplemental-materials-uris", "Supplemental material URIs, comma-separated")
	hasInAppEvents := fs.Bool("has-in-app-events", false, "Indicate in-app events are included")
	launchInSelectMarketsFirst := fs.Bool("launch-in-select-markets-first", false, "Launch in select markets first")
	notes := fs.String("notes", "", "Internal notes")
	preOrderEnabled := fs.Bool("pre-order-enabled", false, "Enable pre-order")
	appIDs := shared.BindOnceCSVFlag(fs, "app", "Replace related app(s), comma-separated: app ID, exact bundle ID, or exact app name")
	inAppEvents := shared.BindOnceCSVFlag(fs, "in-app-events", "Replace in-app event IDs, comma-separated")
	supportedTerritories := shared.BindOnceCSVFlag(fs, "supported-territories", "Replace supported territories, comma-separated (accepts alpha-2, alpha-3, or exact English country names)")
	shared.ReplacingListFlags(fs, "app", "device-families", "in-app-events", "locales", "supplemental-materials-uris", "supported-territories")
	shared.AllowBlankFlags(fs, "description", "notes")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc nominations update --id NOMINATION_ID --submitted [true|false] [flags]",
		ShortHelp:  "Update a featuring nomination.",
		LongHelp: `Update a featuring nomination.

Apple's live API requires --submitted or --archived even though its OpenAPI schema does not.

Examples:
  asc nominations update --id "NOMINATION_ID" --submitted=false --notes "Updated notes"
  asc nominations update --id "NOMINATION_ID" --submitted=false --type NEW_CONTENT --publish-start-date "2026-03-01T08:00:00Z"
  asc nominations update --id "NOMINATION_ID" --archived=true`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedID := strings.TrimSpace(*nominationID)
			if trimmedID == "" {
				return d.RequiredFlag("--id")
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})

			hasAttributeUpdates := visited["name"] ||
				visited["type"] ||
				visited["description"] ||
				visited["submitted"] ||
				visited["archived"] ||
				visited["publish-start-date"] ||
				visited["publish-end-date"] ||
				visited["device-families"] ||
				visited["locales"] ||
				visited["supplemental-materials-uris"] ||
				visited["has-in-app-events"] ||
				visited["launch-in-select-markets-first"] ||
				visited["notes"] ||
				visited["pre-order-enabled"]
			hasRelationshipUpdates := visited["app"] || visited["in-app-events"] || visited["supported-territories"]

			if !hasAttributeUpdates && !hasRelationshipUpdates {
				return d.UpdateFlagRequired(fs, name, nomType, description, submitted, archived, publishStartDate, publishEndDate, deviceFamilies, locales, supplementalMaterialsURIs, hasInAppEvents, launchInSelectMarketsFirst, notes, preOrderEnabled, appIDs, inAppEvents, supportedTerritories)
			}
			if !visited["submitted"] && !visited["archived"] {
				fmt.Fprintln(d.IO.ErrOut, "Error: --submitted or --archived is required by Apple's live API")
				return shared.MissingRequiredUsageError("")
			}

			var attrs *asc.NominationUpdateAttributes
			if hasAttributeUpdates {
				attrsValue := asc.NominationUpdateAttributes{}
				if visited["name"] {
					value := strings.TrimSpace(*name)
					if err := validateNominationName(d, value); err != nil {
						return err
					}
					attrsValue.Name = &value
				}
				if visited["type"] {
					if strings.TrimSpace(*nomType) == "" {
						return d.RequiredFlag("--type")
					}
					normalized, err := normalizeNominationType(*nomType)
					if err != nil {
						fmt.Fprintln(d.IO.ErrOut, "Error:", err)
						return shared.HelpErrorFor(err)
					}
					nomTypeValue := asc.NominationType(normalized)
					attrsValue.Type = &nomTypeValue
				}
				if visited["description"] {
					value := strings.TrimSpace(*description)
					attrsValue.Description = &value
				}
				if visited["submitted"] {
					value := *submitted
					attrsValue.Submitted = &value
				}
				if visited["archived"] {
					value := *archived
					attrsValue.Archived = &value
				}
				if visited["publish-start-date"] {
					normalized, err := normalizeNominationPublishDate("--publish-start-date", *publishStartDate, true)
					if err != nil {
						fmt.Fprintln(d.IO.ErrOut, "Error:", err)
						return shared.HelpErrorFor(err)
					}
					attrsValue.PublishStartDate = &normalized
				}
				if visited["publish-end-date"] {
					normalized, err := normalizeNominationPublishDate("--publish-end-date", *publishEndDate, true)
					if err != nil {
						fmt.Fprintln(d.IO.ErrOut, "Error:", err)
						return shared.HelpErrorFor(err)
					}
					attrsValue.PublishEndDate = &normalized
				}
				if visited["device-families"] {
					deviceFamilyValues, err := shared.NormalizeSelection(strings.ToUpper(deviceFamilies.String()), nominationDeviceFamilyList(), "--device-families")
					if err != nil {
						fmt.Fprintln(d.IO.ErrOut, "Error:", err)
						return flag.ErrHelp
					}
					if len(deviceFamilyValues) == 0 {
						return d.RequiredFlagError("--device-families", "nominations update: --device-families is required")
					}
					attrsValue.DeviceFamilies = normalizeNominationDeviceFamilyAttributes(deviceFamilyValues)
				}
				if visited["locales"] {
					localesValue, err := normalizeNominationLocales(locales.String())
					if err != nil {
						return d.UsageErr(err)
					}
					if len(localesValue) == 0 {
						return d.RequiredFlagError("--locales", "nominations update: --locales is required")
					}
					attrsValue.Locales = localesValue
				}
				if visited["supplemental-materials-uris"] {
					supplementalValue := shared.SplitCSV(supplementalMaterialsURIs.String())
					if len(supplementalValue) == 0 {
						return d.RequiredFlagError("--supplemental-materials-uris", "nominations update: --supplemental-materials-uris is required")
					}
					attrsValue.SupplementalMaterialsURIs = supplementalValue
				}
				if visited["has-in-app-events"] {
					value := *hasInAppEvents
					attrsValue.HasInAppEvents = &value
				}
				if visited["launch-in-select-markets-first"] {
					value := *launchInSelectMarketsFirst
					attrsValue.LaunchInSelectMarketsFirst = &value
				}
				if visited["notes"] {
					value := strings.TrimSpace(*notes)
					attrsValue.Notes = &value
				}
				if visited["pre-order-enabled"] {
					value := *preOrderEnabled
					attrsValue.PreOrderEnabled = &value
				}
				if attrsValue.PublishStartDate != nil && attrsValue.PublishEndDate != nil {
					if err := shared.ValidateEndNotBeforeStart("--publish-start-date", *attrsValue.PublishStartDate, "--publish-end-date", *attrsValue.PublishEndDate); err != nil {
						return d.UsageErr(err)
					}
				}
				attrs = &attrsValue
			}

			var relationships *asc.NominationRelationships
			var appValues []string
			if hasRelationshipUpdates {
				relationshipValue := asc.NominationRelationships{}
				if visited["app"] {
					appValues = shared.SplitCSV(appIDs.String())
					if len(appValues) == 0 {
						return d.RequiredFlagError("--app", "nominations update: --app is required")
					}
				}
				if visited["in-app-events"] {
					eventValues := shared.SplitCSV(inAppEvents.String())
					if len(eventValues) == 0 {
						return d.RequiredFlagError("--in-app-events", "nominations update: --in-app-events is required")
					}
					relationshipValue.InAppEvents = buildNominationRelationshipList(asc.ResourceTypeAppEvents, eventValues)
				}
				if visited["supported-territories"] {
					territoryValues, err := normalizeNominationTerritories(supportedTerritories.String())
					if err != nil {
						return d.UsageErr(err)
					}
					if len(territoryValues) == 0 {
						return d.RequiredFlagError("--supported-territories", "nominations update: --supported-territories is required")
					}
					relationshipValue.SupportedTerritories = buildNominationRelationshipList(asc.ResourceTypeTerritories, territoryValues)
				}
				relationships = &relationshipValue
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("nominations update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if len(appValues) > 0 {
				appValues, err = resolveNominationApps(requestCtx, client, shared.AppSelectorFromFlag, appValues)
				if err != nil {
					return fmt.Errorf("nominations update: %w", err)
				}
				relationships.RelatedApps = buildNominationRelationshipList(asc.ResourceTypeApps, appValues)
			}

			resp, err := client.UpdateNomination(requestCtx, trimmedID, attrs, relationships)
			if err != nil {
				return fmt.Errorf("nominations update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newNominationsDeleteCommand returns the nominations delete subcommand.
func newNominationsDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "nominations delete",
		Name:        "delete",
		ShortUsage:  "asc nominations delete --id NOMINATION_ID --confirm",
		ShortHelp:   "Delete a featuring nomination.",
		LongHelp: `Delete a featuring nomination.

Examples:
  asc nominations delete --id "NOMINATION_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "Nomination ID (required)",
		IDType:  "nominations",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteNomination(ctx, id)
		},
		Result: func(id string) any {
			return &asc.DeleteResult{ID: id, Deleted: true}
		},
	})
}

func resolveNominationApps(ctx context.Context, client *asc.Client, source shared.AppSelectorSource, selectors []string) ([]string, error) {
	appIDs := make([]string, 0, len(selectors))
	for _, selector := range selectors {
		appID, err := shared.ResolveScopedAppID(ctx, client, shared.AppSelector{Value: selector, Source: source})
		if err != nil {
			return nil, err
		}
		appIDs = append(appIDs, appID)
	}
	return appIDs, nil
}

// normalizeNominationLocales canonicalizes the locales. Apple answers 500 to a
// bare language such as "en" that it only knows with a region.
func normalizeNominationLocales(value string) ([]string, error) {
	locales := shared.SplitCSV(value)
	for i, locale := range locales {
		canonical, err := shared.CanonicalizeAppStoreLocalizationLocale(locale)
		if err != nil {
			return nil, shared.WithDiagnostic(fmt.Errorf("--locales: %w", err), shared.DiagnosticInvalidInput, "--locales")
		}
		locales[i] = canonical
	}
	return locales, nil
}

func normalizeNominationTerritories(value string) ([]string, error) {
	territories, err := shared.NormalizeASCTerritoryCSV(value)
	if err != nil {
		return nil, shared.TerritoryFlagError("--supported-territories", err)
	}
	return territories, nil
}

func normalizeNominationType(value string) (string, error) {
	trimmed := strings.ToUpper(strings.TrimSpace(value))
	if trimmed == "" {
		return "", &shared.MissingFlagError{Flag: "--type"}
	}
	if _, ok := nominationTypes[trimmed]; !ok {
		return "", fmt.Errorf("--type must be one of: %s", strings.Join(nominationTypeList(), ", "))
	}
	return trimmed, nil
}

func normalizeNominationPublishDate(flagName, value string, required bool) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		if required {
			return "", &shared.MissingFlagError{Flag: flagName}
		}
		return "", nil
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.Format(time.RFC3339), nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.Format(time.RFC3339Nano), nil
	}
	return "", fmt.Errorf("%s must be in RFC3339 format (e.g., 2026-02-01T08:00:00Z)", flagName)
}

func normalizeNominationDeviceFamilyAttributes(values []string) []asc.DeviceFamily {
	families := make([]asc.DeviceFamily, 0, len(values))
	for _, value := range values {
		families = append(families, asc.DeviceFamily(value))
	}
	return families
}

func buildNominationRelationshipList(resourceType asc.ResourceType, ids []string) *asc.RelationshipList {
	if len(ids) == 0 {
		return nil
	}
	data := make([]asc.ResourceData, 0, len(ids))
	for _, id := range ids {
		data = append(data, asc.ResourceData{
			Type: resourceType,
			ID:   id,
		})
	}
	return &asc.RelationshipList{Data: data}
}

var nominationTypes = map[string]struct{}{
	"APP_LAUNCH":       {},
	"APP_ENHANCEMENTS": {},
	"NEW_CONTENT":      {},
}

func nominationTypeList() []string {
	return []string{"APP_LAUNCH", "APP_ENHANCEMENTS", "NEW_CONTENT"}
}

// fetchNominationsOfEveryStatus reads every page of each status and merges them
// into one response. Apple's OpenAPI schema types filter[state] as an array,
// but the live API rejects more than one value.
func fetchNominationsOfEveryStatus(ctx context.Context, statuses []string, fetch func(states []string, limit int, next string) (*asc.NominationsResponse, error)) (asc.PaginatedResponse, error) {
	const pageLimit = 200
	remaining := statuses
	// A status whose last page was read continues with the next status, which
	// stands in for the next link.
	fetchStatusOrPage := func(next string) (asc.PaginatedResponse, error) {
		var page *asc.NominationsResponse
		var err error
		if len(remaining) > 0 && next == remaining[0] {
			page, err = fetch(remaining[:1], pageLimit, "")
			remaining = remaining[1:]
		} else {
			page, err = fetch(nil, 0, next)
		}
		if err != nil {
			return nil, err
		}
		if page.Links.Next == "" && len(remaining) > 0 {
			page.Links.Next = remaining[0]
		}
		return page, nil
	}
	first, err := fetchStatusOrPage(statuses[0])
	if err != nil {
		return nil, err
	}
	return asc.PaginateAll(ctx, first, func(_ context.Context, next string) (asc.PaginatedResponse, error) {
		return fetchStatusOrPage(next)
	})
}

func nominationStateList() []string {
	return []string{"DRAFT", "SUBMITTED", "ARCHIVED"}
}

func nominationSortList() []string {
	return []string{
		"lastModifiedDate",
		"-lastModifiedDate",
		"publishStartDate",
		"-publishStartDate",
		"publishEndDate",
		"-publishEndDate",
		"name",
		"-name",
		"type",
		"-type",
	}
}

func nominationFieldsList() []string {
	return []string{
		"name",
		"type",
		"description",
		"createdDate",
		"lastModifiedDate",
		"submittedDate",
		"state",
		"publishStartDate",
		"publishEndDate",
		"deviceFamilies",
		"locales",
		"supplementalMaterialsUris",
		"hasInAppEvents",
		"launchInSelectMarketsFirst",
		"notes",
		"preOrderEnabled",
		"relatedApps",
		"createdByActor",
		"lastModifiedByActor",
		"submittedByActor",
		"inAppEvents",
		"supportedTerritories",
	}
}

// nominationIncludedResources maps each --include value to the resource it
// returns. inAppEvents and supportedTerritories get no field flag: Apple
// rejects every spec fields[appEvents] and fields[territories] value here with
// 400 "is not a valid field name".
var nominationIncludedResources = map[string]string{
	"relatedApps":         "apps",
	"createdByActor":      "actors",
	"lastModifiedByActor": "actors",
	"submittedByActor":    "actors",
}

func nominationIncludeList() []string {
	return []string{
		"relatedApps",
		"createdByActor",
		"lastModifiedByActor",
		"submittedByActor",
		"inAppEvents",
		"supportedTerritories",
	}
}

func nominationDeviceFamilyList() []string {
	return []string{"IPHONE", "IPAD", "APPLE_TV", "APPLE_WATCH", "MAC", "VISION"}
}
