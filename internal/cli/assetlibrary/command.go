// Package assetlibrary exposes live-verified public Asset Library operations.
package assetlibrary

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// NewCommand returns the Asset Library command group, built on d.
func NewCommand(d *shared.Deps) *ffcli.Command {
	return group(d, "asset-library", "asc asset-library <subcommand> [flags]", "Inspect Asset Library media and specifications, and upload images and videos.",
		group(d, "manifest", "asc asset-library manifest <subcommand> [flags]", "Plan multi-locale creative manifests.", manifestPlanCommand(d), manifestApplyCommand(d)),
		readCommand(d, "asset-library", "view", "Read an app's Asset Library.", "app", "/v1/apps/%s/assetLibrary", false),
		group(d, "images", "asc asset-library images <subcommand> [flags]", "Inspect and upload Asset Library images.",
			imagesUploadCommand(d),
			readCommand(d, "asset-library images", "list", "List images in an Asset Library.", "library-id", "/v1/appAssetLibraries/%s/images", true),
			readCommand(d, "asset-library images", "view", "Read an Asset Library image.", "id", "/v1/appAssetLibraryImages/%s", false),
			d.DeprecateCommand(readCommand(d, "asset-library images", "placements", "List where an Asset Library image is used.", "id", "/v1/appAssetLibraryImages/%s/placements", true), "asc asset-library images placements", "asc asset-library placements list --image-id ID"),
			lifecycleCommand(d, "rename", "appAssetLibraryImages"), lifecycleCommand(d, "archive", "appAssetLibraryImages"), lifecycleCommand(d, "unarchive", "appAssetLibraryImages"), lifecycleCommand(d, "delete", "appAssetLibraryImages")),
		group(d, "videos", "asc asset-library videos <subcommand> [flags]", "Inspect and upload Asset Library videos.",
			videosUploadCommand(d),
			readCommand(d, "asset-library videos", "list", "List videos in an Asset Library.", "library-id", "/v1/appAssetLibraries/%s/videos", true),
			readCommand(d, "asset-library videos", "view", "Read an Asset Library video.", "id", "/v1/appAssetLibraryVideos/%s", false),
			d.DeprecateCommand(readCommand(d, "asset-library videos", "placements", "List where an Asset Library video is used.", "id", "/v1/appAssetLibraryVideos/%s/placements", true), "asc asset-library videos placements", "asc asset-library placements list --video-id ID"),
			lifecycleCommand(d, "rename", "appAssetLibraryVideos"), lifecycleCommand(d, "archive", "appAssetLibraryVideos"), lifecycleCommand(d, "unarchive", "appAssetLibraryVideos"), lifecycleCommand(d, "delete", "appAssetLibraryVideos"), lifecycleCommand(d, "set-poster-frame", "appAssetLibraryVideos")),
		d.AssetLibraryPlacementsCommand(),
		readCommand(d, "asset-library", "specs", "Read Apple's current asset dimensions and placement policies.", "", "/v1/appAssetLibraryRefData", false))
}

func group(d *shared.Deps, name, shortUsage, help string, children ...*ffcli.Command) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       name,
		ShortUsage: shortUsage,
		ShortHelp:  help,
		LongHelp: help + ` The public image and video list filters are documented in Apple's OpenAPI 4.5.1. Image and video upload is supported.

Use asc review items add with --item-type appAssetLibraryImages or
appAssetLibraryVideos to add assets to a review submission, then use
asc review submissions-submit --id SUBMISSION_ID --confirm to submit it.
Separate asset review requires an approved app version. For the first app
version, place the assets on the version with asc asset-library placements
create and submit the version: placed assets are reviewed with it, and adding
them as review items fails with "Asset is locked by an embedded review
submission".

Examples:
  asc asset-library view --app APP_ID
  asc asset-library images list --app APP_ID
  asc asset-library images list --library-id LIBRARY_ID --paginate
  asc asset-library images view --id IMAGE_ID
  asc asset-library images upload --app APP_ID --file ./header.png
  asc asset-library images upload --library-id LIBRARY_ID --file ./header.png
  asc asset-library placements list --image-id IMAGE_ID
  asc asset-library placements create --version-localization-id LOCALIZATION_ID --image-id IMAGE_ID --placement-type PRODUCT_PAGE_HEADER_ASSET
  asc asset-library videos list --app APP_ID
  asc asset-library videos list --library-id LIBRARY_ID
  asc asset-library specs
  asc asset-library specs --placement-type APP_SCREENSHOT --feature APP_STORE_VERSIONS`,
	}, children...)
}

var resourceIDPattern = &lazyregexp.Regexp{Expr: `^[A-Za-z0-9_-]+$`}

var selectorUsage = map[string]string{
	"app":        "App Store Connect app ID, bundle ID or exact app name",
	"library-id": "Asset Library ID or API self-link (find it with asc asset-library view --app APP_ID)",
	"id":         "Asset ID or API self-link",
}

// bindLibraryAppFlag binds --app, which selects the app's own Asset Library in
// place of --library-id.
func bindLibraryAppFlag(fs *flag.FlagSet) *string {
	return shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID, bundle ID or exact app name whose Asset Library to use (instead of --library-id)")
}

// validateLibrarySelector requires exactly one of --library-id and --app.
func validateLibrarySelector(d *shared.Deps, command, libraryID, app string) error {
	switch {
	case libraryID != "" && app != "":
		return shared.WithJSONRecoveryHint(shared.WithDiagnostic(d.InvalidUsageErrorf("%s: --library-id and --app are mutually exclusive", command), shared.DiagnosticConflictingInput, "--library-id"), "Pass either --app or --library-id, not both.")
	case libraryID == "" && app == "":
		return shared.WithJSONRecoveryHint(shared.WithDiagnostic(d.MissingUsageErrorf("%s: --library-id or --app is required", command), shared.DiagnosticRequiredInputMissing, ""), "Pass --app APP_ID, or --library-id LIBRARY_ID from asc asset-library view --app APP_ID.")
	case libraryID != "" && !resourceIDPattern.MatchString(libraryID):
		return shared.WithDiagnostic(d.InvalidUsageErrorf("%s: --library-id must be a resource ID", command), shared.DiagnosticInvalidInput, "--library-id")
	}
	return nil
}

func resolveApp(ctx context.Context, d *shared.Deps, client *asc.Client, app string) (string, error) {
	lookupCtx, cancel := d.Timeout(ctx)
	defer cancel()
	return shared.ResolveAppIDWithLookup(lookupCtx, client, app)
}

// appLibraryID resolves an app ID, bundle ID or exact app name to the ID of
// the app's Asset Library through the request asset-library view --app makes.
func appLibraryID(ctx context.Context, d *shared.Deps, client *asc.Client, app string) (string, error) {
	appID, err := resolveApp(ctx, d, client, app)
	if err != nil {
		return "", err
	}
	return libraryIDOfApp(ctx, d, client, appID)
}

func readCommand(d *shared.Deps, parent, name, help, selector, path string, collection bool) *ffcli.Command {
	fs := d.NewFlagSet(name, flag.ExitOnError)
	id := new(string)
	resourceType := "appAssetLibraries"
	if selector != "" {
		switch selector {
		case "app":
			resourceType = "apps"
		case "id":
			resourceType = "appAssetLibraryImages"
			if strings.Contains(path, "/appAssetLibraryVideos/") {
				resourceType = "appAssetLibraryVideos"
			}
		}
		id = shared.BindResourceIDFlag(fs, selector, resourceType, selectorUsage[selector])
	}
	var limit int
	var next string
	var paginate bool
	if collection {
		fs.IntVar(&limit, "limit", 0, "Maximum results per page (1-200; 0 uses server default)")
		fs.StringVar(&next, "next", "", shared.NextFlagUsage)
		fs.BoolVar(&paginate, "paginate", false, shared.PaginateFlagUsage)
	}
	var filters *libraryListFilters
	app := new(string)
	if name == "list" && selector == "library-id" {
		filters = bindLibraryListFilters(fs)
		app = bindLibraryAppFlag(fs)
	}
	var specs *specsFilters
	if name == "specs" {
		specs = bindSpecsFilters(fs)
	}
	var placementFilters *shared.PlacementFilters
	if name == "placements" {
		placementFilters = shared.BindPlacementFilters(fs, resourceType)
	}
	longHelp := ""
	if specs != nil {
		longHelp = help + "\n\nFilter placement types, placement profile groups, features and specifications using comma-separated tokens. Apple validates values."
	}
	if placementFilters != nil {
		longHelp = help + "\n\nFilter by placement type, placement group, state, media, localization or placement ID using comma-separated tokens. State values are validated by Apple. Sort by createdDate, lastModifiedDate or placementGroupPosition; prefix a field with - for descending order. Filter and sort flags cannot be combined with --next."
	}
	if filters != nil {
		longHelp = help + "\n\nFilter category, state, specification IDs, asset IDs and reference names using comma-separated tokens. State values are validated by Apple. Sort by referenceName, createdDate or lastModifiedDate; prefix a field with - for descending order. Filter and sort flags cannot be combined with --next."
	}
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: name, ShortUsage: "asc " + parent + " " + name + " [flags]", ShortHelp: help, FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		LongHelp: longHelp,
		Exec: func(ctx context.Context, args []string) error {
			if err := shared.ValidateBoundOutputFlags(fs); err != nil {
				return d.UsageErr(fmt.Errorf("asset-library %s: %w", name, err))
			}
			if collection {
				conflicts := []string{"limit"}
				if filters != nil {
					conflicts = append(append(conflicts, libraryListFilterFlags...), "app")
				}
				if placementFilters != nil {
					conflicts = append(conflicts, placementFilters.Names()...)
				}
				if err := d.ValidatePaginationFlags(ctx, fs, parent+" "+name, 200, conflicts...); err != nil {
					return err
				}
			}
			resourceID := strings.TrimSpace(*id)
			appValue := strings.TrimSpace(*app)
			if selector == "app" {
				resourceID = d.ResolveAppID(resourceID)
				appValue = resourceID
			}
			if filters != nil && next == "" {
				if err := validateLibrarySelector(d, parent+" "+name, resourceID, appValue); err != nil {
					return err
				}
			} else if selector != "" && next == "" && resourceID == "" {
				return d.RequiredFlagError("--"+selector, "asset-library: --"+selector+" is required")
			}
			if next != "" && resourceID != "" && selector != "app" {
				page, err := url.Parse(next)
				if err != nil || page.EscapedPath() != fmt.Sprintf(path, url.PathEscape(resourceID)) {
					return d.InvalidUsageErrorf("asset-library: --next is not a page of --%s %q", selector, resourceID)
				}
			}
			query := url.Values{}
			var err error
			switch {
			case filters != nil:
				query, err = filters.query(d, fs)
			case specs != nil:
				query, err = specs.query(d, fs)
			}
			if err != nil {
				return err
			}
			if placementFilters != nil {
				if err := placementFilters.Apply(query); err != nil {
					return d.UsageErr(fmt.Errorf("asset-library: %w", err))
				}
			}
			if selector != "" && next == "" && appValue == "" && !resourceIDPattern.MatchString(resourceID) {
				return d.InvalidUsageErrorf("asset-library: --%s must be a resource ID", selector)
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("asset-library: %w", err)
			}
			if next == "" && appValue != "" {
				if selector == "app" {
					resourceID, err = resolveApp(ctx, d, client, appValue)
				} else {
					resourceID, err = appLibraryID(ctx, d, client, appValue)
				}
				if err != nil {
					return fmt.Errorf("asset-library: %w", err)
				}
			}
			target := path
			if selector != "" && next == "" {
				target = fmt.Sprintf(path, url.PathEscape(resourceID))
			}
			if next != "" {
				if err := asc.ValidateNextPage(ctx, next, fmt.Sprintf(path, "ID")); err != nil {
					return fmt.Errorf("asset-library: %w", err)
				}
				target = next
			} else {
				pageLimit := limit
				if paginate && pageLimit == 0 {
					pageLimit = 200
				}
				if pageLimit > 0 {
					query.Set("limit", strconv.Itoa(pageLimit))
				}
				if len(query) > 0 {
					target += "?" + query.Encode()
				}
			}
			var response []byte
			if paginate {
				response, err = client.RawPaginatedGET(ctx, target, d.Timeout)
			} else {
				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()
				response, err = client.RawRequest(requestCtx, "GET", target, nil)
			}
			if err != nil {
				return fmt.Errorf("asset-library: %w", err)
			}
			if err := asc.ValidateAssetLibraryResponse(response); err != nil {
				return err
			}
			render := func(markdown bool) error {
				headers, rows, err := asc.AssetLibraryRows(response)
				if err != nil {
					return err
				}
				if markdown {
					return asc.WriteMarkdownTo(d.IO.Out, headers, rows)
				}
				return asc.WriteTableTo(d.IO.Out, headers, rows)
			}
			return d.PrintOutputWithRenderers(json.RawMessage(response), *output.Output, *output.Pretty, func() error { return render(false) }, func() error { return render(true) })
		},
	}
}
