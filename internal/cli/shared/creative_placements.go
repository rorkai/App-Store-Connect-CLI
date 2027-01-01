package shared

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

var placementLocalizationID = &lazyregexp.Regexp{Expr: `^[A-Za-z0-9_-]+$`}

// CreativePlacementsCommand is the deprecated placements group of one
// localization type. It keeps the --localization-id shape and prints a
// warning that names the asc asset-library placements replacement.
func (d *Deps) CreativePlacementsCommand(resource, prefix, label string) *ffcli.Command {
	parents := []placementParent{{"localization-id", resource, label}}
	subcommands := []*ffcli.Command{creativePlacementsListCommand(d, parents, prefix, label), creativePlacementViewCommand(d, prefix), creativePlacementCreateCommand(d, parents, prefix, label)}
	// Official ordering requests accept version, CPP, and PPO parents only.
	if resource != "appEventLocalizations" {
		subcommands = append(subcommands, creativePlacementReorderCommand(d, parents, prefix, label))
	}
	subcommands = append(subcommands, creativePlacementSwapCommand(d, parents, prefix, label), creativePlacementDeleteCommand(d, prefix))
	group := NewGroupCommand(d, GroupHelp{
		Name:       "placements",
		ShortUsage: "asc " + prefix + " placements <subcommand> [flags]",
		ShortHelp:  "Manage localized asset library placements.",
	}, subcommands...)
	return d.deprecatePlacementsGroup(group, prefix, "--"+placementParentFor(resource).flag)
}

func creativePlacementsListCommand(d *Deps, parentOptions []placementParent, prefix, label string) *ffcli.Command {
	fs := d.NewFlagSet("placements list", flag.ExitOnError)
	parents := bindPlacementParents(fs, parentOptions)
	legacy := len(parentOptions) == 1
	filterResource, listTypes := "", assetPlacementTypes
	if legacy {
		filterResource, listTypes = parentOptions[0].resource, creativePlacementFilterTypes(parentOptions[0].resource)
	}
	kind := fs.String("placement-type", "", "Filter by placement types, comma-separated: "+strings.Join(listTypes, ", "))
	group := fs.String("placement-group", "", "Filter by placement group IDs, comma-separated")
	includeValues := []string{"image", "video", "appEventLocalization", "appStoreVersionLocalization", "appCustomProductPageLocalization", "appStoreVersionExperimentTreatmentLocalization", "retentionMessageVersion"}
	include := fs.String("include", "", "Include related resources, comma-separated: "+strings.Join(includeValues, ", "))
	includedFields := BindIncludedFieldFlags(fs, map[string]string{"image": "appAssetLibraryImages", "video": "appAssetLibraryVideos", "retentionMessageVersion": "retentionMessageVersions"})
	filters := BindPlacementFilters(fs, filterResource)
	var version *placementVersion
	if !legacy {
		version = bindPlacementVersion(fs)
	}
	limit := fs.Int("limit", 0, "Maximum results per page (1-200; 0 uses server default)")
	next := fs.String("next", "", NextFlagUsage)
	paginate := fs.Bool("paginate", false, PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	shortUsage, longHelp := "asc "+prefix+" placements list [flags]", "List asset placements for "+label+". These placement reads are documented in Apple's published OpenAPI 4.5.1. Apple enforces availability and permissions for the selected localization. Empty data means no matching asset is assigned. JSON preserves Apple's full envelope and included media. Filter and sort flags cannot be combined with --next.\n\nExamples:\n  asc "+prefix+" placements list --localization-id ID --placement-type "+listTypes[0]+"\n  asc "+prefix+" placements list --localization-id ID --placement-type "+listTypes[1]+" --include image,video\n  asc "+prefix+" placements list --localization-id ID --paginate --output table\n  asc "+prefix+" placements list --localization-id ID --state FAILED --sort -lastModifiedDate"
	if !legacy {
		shortUsage = "asc " + prefix + " placements list (" + parents.choices(" | ") + " ID | --version-id ID | --app APP --version VERSION) [flags]"
		longHelp = canonicalPlacementsListHelp
	}
	return &ffcli.Command{
		Name: "list", ShortHelp: "List asset placements for " + label + ".",
		ShortUsage: shortUsage, FlagSet: fs, UsageFunc: d.DefaultUsageFunc, LongHelp: longHelp,
		Exec: func(ctx context.Context, args []string) error {
			if err := ValidateBoundOutputFlags(fs); err != nil {
				return d.UsageErr(fmt.Errorf("%s placements list: %w", prefix, err))
			}
			if err := d.ValidatePaginationFlags(ctx, fs, prefix+" placements list", 200, append([]string{"placement-type", "placement-group", "include", "limit"}, filters.Names()...)...); err != nil {
				return err
			}
			wholeVersion := firstSetFlag(fs, placementVersionFlagNames...) != ""
			if wholeVersion {
				if err := d.RejectBlankFlags(fs, placementVersionFlagNames...); err != nil {
					return err
				}
				if name := firstSetFlag(fs, "next", "limit"); name != "" {
					return WithDiagnostic(d.InvalidUsageErrorf(prefix+" placements list: --%s does not apply to a whole version; every page is read", name), DiagnosticConflictingInput, "--"+name)
				}
			}
			parent, localizationID, assetFilters, err := parents.listParent(*next != "", wholeVersion)
			if err != nil {
				usage := d.UsageErr(fmt.Errorf("%s placements list: %w", prefix, err))
				if diagnostic, ok := DiagnosticFromError(err); ok {
					return WithDiagnostic(usage, diagnostic.Code, diagnostic.Parameter)
				}
				return usage
			}
			if wholeVersion {
				if err := version.validate(d, prefix+" placements list"); err != nil {
					return err
				}
				parent.flag = firstSetFlag(fs, "version", "version-id")
			}
			if name := filters.rejectedBy(parent.resource); name != "" {
				return WithDiagnostic(d.InvalidUsageErrorf(prefix+" placements list: --%s cannot be combined with --%s", name, parent.flag), DiagnosticConflictingInput, "--"+name)
			}
			if parent.resource == "retentionMessageVersions" {
				if name := firstSetFlag(fs, "placement-type", "placement-group", "state", "version-localization", "custom-page-localization", "treatment-localization", "event-localization", "placement-id", "sort", "limit", "next", "paginate"); name != "" {
					return d.InvalidUsageErrorf(prefix+" placements list: --%s is not supported with --%s; a retention message version has at most one placement", name, parent.flag)
				}
			}
			allowedTypes := listTypes
			if !legacy && parent.resource != "" && parent.resource != "appAssetLibraryImages" && parent.resource != "appAssetLibraryVideos" {
				allowedTypes = creativePlacementFilterTypes(parent.resource)
			}
			kinds, err := validatedPlacementCSV(*kind, allowedTypes)
			if err != nil {
				if !legacy {
					return d.UsageErr(fmt.Errorf("%s placements list: --placement-type %w; allowed with --%s: %s", prefix, err, parent.flag, strings.Join(allowedTypes, ", ")))
				}
				return d.UsageErr(fmt.Errorf("%s placements list: --placement-type %w", prefix, err))
			}
			groups, err := placementIDsCSV(*group)
			if err != nil {
				return d.UsageErr(fmt.Errorf("%s placements list: --placement-group %w", prefix, err))
			}
			includes, err := validatedPlacementCSV(*include, includeValues)
			if err != nil {
				return d.UsageErr(fmt.Errorf("%s placements list: --include %w", prefix, err))
			}
			included, err := includedFields.ResolveWith(d, prefix+" placements list", *next, SplitCSV(includes))
			if err != nil {
				return err
			}
			q := url.Values{}
			if err := filters.Apply(q); err != nil {
				return d.UsageErr(fmt.Errorf("%s placements list: %w", prefix, err))
			}
			target := "/v1/" + parent.resource + "/" + url.PathEscape(localizationID) + "/placements"
			if parent.resource == "retentionMessageVersions" {
				target = strings.TrimSuffix(target, "s")
			}
			if *next != "" {
				if err := asc.ValidateNextPage(ctx, *next, target); err != nil {
					return fmt.Errorf("%s placements list: %w", prefix, err)
				}
				target = *next
			} else {
				if !wholeVersion && !placementLocalizationID.MatchString(localizationID) {
					return d.InvalidUsageError(prefix + " placements list: --" + parent.flag + " must be a resource ID")
				}
				for param, ids := range assetFilters {
					q.Set(param, ids)
				}
				if kinds != "" {
					q.Set("filter[placementType]", kinds)
				}
				if len(groups) > 0 {
					q.Set("filter[placementGroup]", strings.Join(groups, ","))
				}
				if includes != "" {
					q.Set("include", includes)
				}
				included.AddTo(q)
				pageLimit := *limit
				if (*paginate || wholeVersion) && pageLimit == 0 {
					pageLimit = 200
				}
				if pageLimit > 0 {
					q.Set("limit", strconv.Itoa(pageLimit))
				}
				if len(q) > 0 {
					target += "?" + q.Encode()
				}
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf(prefix+" placements list: %w", err)
			}
			if wholeVersion {
				result, err := version.list(ctx, d, client, q)
				if err != nil {
					return fmt.Errorf(prefix+" placements list: %w", err)
				}
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}
			var response []byte
			if *paginate {
				response, err = client.RawPaginatedGET(ctx, target, d.Timeout)
			} else {
				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()
				response, err = client.RawRequest(requestCtx, "GET", target, nil)
			}
			if err != nil {
				return fmt.Errorf(prefix+" placements list: %w", err)
			}
			rows := asc.CreativePlacementRows
			if parent.resource == "retentionMessageVersions" {
				rows = asc.CreativePlacementResourceRows
			}
			headers, tableRows, err := rows(response)
			if err != nil {
				return err
			}
			return d.PrintOutputRows(json.RawMessage(response), *output.Output, *output.Pretty, headers, tableRows)
		},
	}
}

// creativePlacementFilterTypes returns Apple's filter[placementType] enum, with
// the context's write types first. Reads are wider than writes: filter support
// does not establish creation support.
func creativePlacementFilterTypes(resource string) []string {
	kinds := creativePlacementTypes(resource)
	// The spec also lists RETENTION_MESSAGE_ASSET, but Apple returns 400 "is not a valid filter value" for it.
	for _, kind := range []string{"PRODUCT_PAGE_HEADER_ASSET", "APP_STORE_SEARCH_RESULTS_ASSET", "APP_SCREENSHOT", "APP_PREVIEW", "IMESSAGE_APP_SCREENSHOT", "EVENT_CARD_ASSET", "EVENT_DETAILS_PAGE_ASSET", "SEARCH_RESULTS_ADS_ASSET", "TODAY_TAB_ADS_ASSET"} {
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// Enums for GET /v1/appAssetLibraryPlacements/{id}.
var (
	creativePlacementViewIncludes = []string{"image", "video", "appEventLocalization", "appStoreVersionLocalization", "appCustomProductPageLocalization", "appStoreVersionExperimentTreatmentLocalization", "retentionMessageVersion"}
	creativePlacementViewFields   = []string{"mediaType", "placementType", "placementGroup", "createdDate", "lastModifiedDate", "state", "stateDetails", "image", "video", "appEventLocalization", "appStoreVersionLocalization", "appCustomProductPageLocalization", "appStoreVersionExperimentTreatmentLocalization", "retentionMessageVersion"}
)

func creativePlacementViewCommand(d *Deps, prefix string) *ffcli.Command {
	fs := d.NewFlagSet("placements view", flag.ExitOnError)
	id := BindResourceIDFlag(fs, "id", "appAssetLibraryPlacements", "Asset library placement ID or API self-link")
	include := fs.String("include", "", "Include related resources, comma-separated: "+strings.Join(creativePlacementViewIncludes, ", "))
	fields := fs.String("fields", "", "Placement fields to return, comma-separated: "+strings.Join(creativePlacementViewFields, ", "))
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "view", ShortHelp: "Read one asset placement by ID.",
		ShortUsage: "asc " + prefix + " placements view --id ID [flags]", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		LongHelp: "Read one asset placement with the public GET endpoint. IDs are authoritative: Apple's endpoint has no localization parent, so this command does not check that the placement belongs to this command group's localization type. JSON preserves Apple's full envelope and included resources.\n\nExamples:\n  asc " + prefix + " placements view --id PLACEMENT_ID\n  asc " + prefix + " placements view --id PLACEMENT_ID --include image,video\n  asc " + prefix + " placements view --id PLACEMENT_ID --fields state,stateDetails --output table",
		Exec: func(ctx context.Context, args []string) error {
			if err := ValidateBoundOutputFlags(fs); err != nil {
				return d.UsageErr(fmt.Errorf("%s placements view: %w", prefix, err))
			}
			placementID := strings.TrimSpace(*id)
			if placementID == "" {
				return d.MissingUsageError(prefix + " placements view: --id is required")
			}
			if !creativePlacementID.MatchString(placementID) {
				return d.InvalidUsageError(prefix + " placements view: --id must be a resource ID")
			}
			includes, err := validatedPlacementCSV(*include, creativePlacementViewIncludes)
			if err != nil {
				return d.UsageErr(fmt.Errorf("%s placements view: --include %w", prefix, err))
			}
			selectedFields, err := validatedPlacementCSV(*fields, creativePlacementViewFields)
			if err != nil {
				return d.UsageErr(fmt.Errorf("%s placements view: --fields %w", prefix, err))
			}
			target := "/v1/appAssetLibraryPlacements/" + url.PathEscape(placementID)
			q := url.Values{}
			if includes != "" {
				q.Set("include", includes)
			}
			if selectedFields != "" {
				q.Set("fields[appAssetLibraryPlacements]", selectedFields)
			}
			if len(q) > 0 {
				target += "?" + q.Encode()
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf(prefix+" placements view: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			response, err := client.RawRequest(requestCtx, "GET", target, nil)
			if err != nil {
				return fmt.Errorf(prefix+" placements view: %w", err)
			}
			headers, rows, err := asc.CreativePlacementResourceRows(response)
			if err != nil {
				return err
			}
			return d.PrintOutputRows(json.RawMessage(response), *output.Output, *output.Pretty, headers, rows)
		},
	}
}

func validatedPlacementCSV(raw string, allowed []string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	values := strings.Split(raw, ",")
	for i, value := range values {
		value = strings.TrimSpace(value)
		valid := false
		for _, candidate := range allowed {
			if value == candidate {
				valid = true
				break
			}
		}
		if !valid {
			return "", fmt.Errorf("contains unsupported value %q", value)
		}
		values[i] = value
	}
	return strings.Join(values, ","), nil
}
