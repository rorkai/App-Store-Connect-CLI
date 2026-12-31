package shared

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// placementParent is one resource that owns asset library placements, selected by flag.
type placementParent struct{ flag, resource, label string }

var (
	versionLocalizationParent    = placementParent{"version-localization-id", "appStoreVersionLocalizations", "App Store version localization"}
	customPageLocalizationParent = placementParent{"custom-page-localization-id", "appCustomProductPageLocalizations", "Custom product page localization"}
	eventLocalizationParent      = placementParent{"event-localization-id", "appEventLocalizations", "In-app event localization"}
	treatmentLocalizationParent  = placementParent{"treatment-localization-id", "appStoreVersionExperimentTreatmentLocalizations", "Product page optimization treatment localization"}
	retentionVersionParent       = placementParent{"retention-message-version-id", "retentionMessageVersions", "Retention message version"}
	imageParent                  = placementParent{"image-id", "appAssetLibraryImages", "Asset Library image"}
	videoParent                  = placementParent{"video-id", "appAssetLibraryVideos", "Asset Library video"}
)

func placementParentFor(resource string) placementParent {
	for _, parent := range []placementParent{versionLocalizationParent, customPageLocalizationParent, eventLocalizationParent, treatmentLocalizationParent, retentionVersionParent, imageParent, videoParent} {
		if parent.resource == resource {
			return parent
		}
	}
	return placementParent{}
}

type placementParents struct {
	fs      *flag.FlagSet
	options []placementParent
	ids     []*string
}

func bindPlacementParents(fs *flag.FlagSet, options []placementParent) placementParents {
	ids := make([]*string, len(options))
	for i, parent := range options {
		usage := parent.label + " ID or API self-link"
		if len(options) > 1 && (parent == imageParent || parent == videoParent) {
			usage += "; next to a localization parent, comma-separated IDs narrow its placements"
		}
		ids[i] = BindResourceIDFlag(fs, parent.flag, parent.resource, usage)
	}
	return placementParents{fs, options, ids}
}

// chosen returns the first parent given, its ID, and how many parents were
// given. A single-parent command returns that parent even when it is missing.
func (p placementParents) chosen() (placementParent, string, int) {
	parent, id, given := p.options[0], "", 0
	for i, value := range p.ids {
		if trimmed := strings.TrimSpace(*value); trimmed != "" {
			if given == 0 {
				parent, id = p.options[i], trimmed
			}
			given++
		}
	}
	return parent, id, given
}

func (p placementParents) choices(separator string) string {
	names := make([]string, len(p.options))
	for i, parent := range p.options {
		names[i] = "--" + parent.flag
	}
	return strings.Join(names, separator)
}

func (p placementParents) usage() string {
	if len(p.options) == 1 {
		return "--" + p.options[0].flag + " ID"
	}
	return "(" + p.choices(" | ") + " ID)"
}

func (p placementParents) example() string {
	if len(p.options) == 1 {
		return "--" + p.options[0].flag + " ID"
	}
	return "--" + p.options[0].flag + " LOCALIZATION_ID"
}

func (p placementParents) placementTypesUsage() string {
	if len(p.options) == 1 {
		return strings.Join(creativePlacementTypes(p.options[0].resource), ", ")
	}
	return "allowed values depend on the parent flag (see help)"
}

func (p placementParents) placementTypesHelp() string {
	lines := []string{"Placement types by parent:"}
	for _, parent := range p.options {
		lines = append(lines, fmt.Sprintf("  --%s: %s", parent.flag, strings.Join(creativePlacementTypes(parent.resource), ", ")))
	}
	return strings.Join(lines, "\n")
}

// placementAssetFilters maps filter[image] or filter[video] to comma-separated asset IDs.
type placementAssetFilters map[string]string

// listParent selects the parent of a placement list. On the canonical list,
// --image-id or --video-id alone selects the asset; next to a localization
// parent each narrows that localization's placements to comma-separated assets.
// With version, the parent is every localization of a version, so the returned
// ID is empty and no other localization parent is allowed.
func (p placementParents) listParent(next, version bool) (placementParent, string, placementAssetFilters, error) {
	var empty error
	p.fs.Visit(func(f *flag.Flag) {
		for i, parent := range p.options {
			if empty == nil && f.Name == parent.flag && strings.TrimSpace(*p.ids[i]) == "" {
				empty = WithDiagnostic(fmt.Errorf("--%s must not be empty", parent.flag), DiagnosticInvalidInput, "--"+parent.flag)
			}
		}
	})
	if empty != nil {
		return placementParent{}, "", nil, empty
	}
	if len(p.options) == 1 {
		parent, id, _ := p.chosen()
		if !next && id == "" {
			return parent, "", nil, fmt.Errorf("--%s is %w", parent.flag, inputerror.ErrRequired)
		}
		return parent, id, nil, nil
	}
	var owners, assets []int
	for i, value := range p.ids {
		if strings.TrimSpace(*value) == "" {
			continue
		}
		if parent := p.options[i]; parent == imageParent || parent == videoParent {
			assets = append(assets, i)
		} else {
			owners = append(owners, i)
		}
	}
	required := errors.New("supply exactly one of " + p.choices(", "))
	switch {
	case version && len(owners) > 0:
		name := p.options[owners[0]].flag
		return placementParent{}, "", nil, WithDiagnostic(fmt.Errorf("--%s cannot be combined with --app, --version, --version-id, --platform, or --locale", name), DiagnosticConflictingInput, "--"+name)
	case version:
	case len(owners) > 1:
		return placementParent{}, "", nil, WithDiagnostic(required, DiagnosticConflictingInput, "")
	case len(owners) == 0 && len(assets) > 1:
		return placementParent{}, "", nil, WithDiagnostic(errors.New("supply at most one of --image-id or --video-id"), DiagnosticConflictingInput, "")
	case len(owners) == 0 && len(assets) == 0:
		if next {
			return placementParent{}, "", nil, nil
		}
		return placementParent{}, "", nil, WithDiagnostic(fmt.Errorf("%w; for a whole version use --version-id, or --app with --version", required), DiagnosticRequiredInputMissing, "")
	case len(owners) == 0:
		return p.options[assets[0]], strings.TrimSpace(*p.ids[assets[0]]), nil, nil
	}
	parent, id := versionLocalizationParent, ""
	if !version {
		parent, id = p.options[owners[0]], strings.TrimSpace(*p.ids[owners[0]])
	}
	filters := placementAssetFilters{}
	for _, i := range assets {
		asset := p.options[i]
		switch {
		case parent == retentionVersionParent:
			return placementParent{}, "", nil, WithDiagnostic(fmt.Errorf("--%s cannot be combined with --%s", asset.flag, parent.flag), DiagnosticConflictingInput, "--"+asset.flag)
		case next:
			return placementParent{}, "", nil, WithDiagnostic(fmt.Errorf("--next cannot be combined with --%s", asset.flag), DiagnosticConflictingInput, "--"+asset.flag)
		}
		ids := strings.Split(*p.ids[i], ",")
		for j, assetID := range ids {
			if ids[j] = strings.TrimSpace(assetID); !creativePlacementID.MatchString(ids[j]) {
				return placementParent{}, "", nil, WithDiagnostic(fmt.Errorf("--%s contains an empty or unsupported token %q", asset.flag, ids[j]), DiagnosticInvalidInput, "--"+asset.flag)
			}
		}
		filters["filter["+strings.TrimSuffix(asset.flag, "-id")+"]"] = strings.Join(ids, ",")
	}
	return parent, id, filters, nil
}

func firstSetFlag(fs *flag.FlagSet, names ...string) string {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for _, name := range names {
		if set[name] {
			return name
		}
	}
	return ""
}

const canonicalPlacementsListHelp = `List asset placements by their parent: a version, custom product page, in-app event, or product page optimization treatment localization, a retention message version, or an Asset Library image or video ("where is this asset placed").

Supply exactly one parent flag, or select a whole App Store version with --version-id, or with --app and --version. For a version every localization is read, every page of it, and the output is grouped by locale: JSON has a localizations array whose entries hold Apple's placement resources in placements, and the included media in included. --locale limits it to one localization. The placement filters, --sort, --image-id, --video-id, and --include work the same way there; --limit and --next do not apply.

--image-id or --video-id next to a localization parent narrows that localization's placements to those assets and takes comma-separated IDs; both may be given. --version-localization, --custom-page-localization, --treatment-localization, and --event-localization filter by other localizations and are rejected next to their own parent flag. A retention message version has at most one placement, so it accepts only --include and the included-field flags. JSON preserves Apple's full envelope and included media; empty data means no matching asset is placed. Filter and sort flags cannot be combined with --next.

Examples:
  asc asset-library placements list --version-localization-id LOCALIZATION_ID --placement-type PRODUCT_PAGE_HEADER_ASSET
  asc asset-library placements list --version-localization-id LOCALIZATION_ID --include image,video --paginate
  asc asset-library placements list --app APP_ID --version 1.2.3
  asc asset-library placements list --version-id VERSION_ID --locale en-US --state INVALID
  asc asset-library placements list --custom-page-localization-id LOCALIZATION_ID --state INVALID --sort -lastModifiedDate
  asc asset-library placements list --event-localization-id LOCALIZATION_ID --placement-type EVENT_CARD_ASSET
  asc asset-library placements list --retention-message-version-id VERSION_ID --include image
  asc asset-library placements list --image-id IMAGE_ID --paginate
  asc asset-library placements list --version-localization-id LOCALIZATION_ID --image-id IMAGE_ID`

// AssetLibraryPlacementsCommand is the canonical placements group under
// asc asset-library, with each parent chosen by exactly one flag.
func (d *Deps) AssetLibraryPlacementsCommand() *ffcli.Command {
	const prefix = "asset-library"
	writeParents := []placementParent{versionLocalizationParent, customPageLocalizationParent, eventLocalizationParent, treatmentLocalizationParent}
	createParents := append(append([]placementParent{}, writeParents...), retentionVersionParent)
	// Official ordering requests accept version, CPP, and PPO parents only.
	orderParents := []placementParent{versionLocalizationParent, customPageLocalizationParent, treatmentLocalizationParent}
	listParents := append(append([]placementParent{}, createParents...), imageParent, videoParent)
	return NewGroupCommand(d, GroupHelp{
		Name:       "placements",
		ShortUsage: "asc asset-library placements <subcommand> [flags]",
		ShortHelp:  "List, create, swap, order, and remove asset placements.",
		LongHelp: `Place Asset Library images and videos on App Store version, custom product page, in-app event, and product page optimization treatment localizations, and on retention message versions. Each command takes exactly one parent flag.

Examples:
  asc asset-library placements list --version-localization-id LOCALIZATION_ID
  asc asset-library placements list --image-id IMAGE_ID
  asc asset-library placements create --version-localization-id LOCALIZATION_ID --image-id IMAGE_ID --placement-type PRODUCT_PAGE_HEADER_ASSET
  asc asset-library placements swap --custom-page-localization-id LOCALIZATION_ID --image-id IMAGE_ID --placement-type PRODUCT_PAGE_HEADER_ASSET --placement-id OLD_PLACEMENT_ID --confirm
  asc asset-library placements reorder --version-localization-id LOCALIZATION_ID --placement-group IPHONE_DUO_PROFILE --placement-ids FIRST_ID,SECOND_ID
  asc asset-library placements delete --id PLACEMENT_ID --confirm`,
	},
		creativePlacementsListCommand(d, listParents, prefix, "a localization, retention message version, or asset"),
		creativePlacementViewCommand(d, prefix),
		creativePlacementCreateCommand(d, createParents, prefix, "a localization or retention message version"),
		creativePlacementReorderCommand(d, orderParents, prefix, "a version, custom product page, or treatment localization"),
		creativePlacementSwapCommand(d, writeParents, prefix, "a localization"),
		creativePlacementDeleteCommand(d, prefix),
	)
}

// deprecatePlacementsGroup marks an old placements group deprecated. Each
// subcommand still runs unchanged after a one-line stderr warning that names
// its asc asset-library placements replacement; parentFlag replaces the old
// parent flag where the subcommand takes one.
func (d *Deps) deprecatePlacementsGroup(group *ffcli.Command, prefix, parentFlag string) *ffcli.Command {
	replacement := "asc asset-library placements"
	group.ShortHelp = "DEPRECATED: use `" + replacement + "`."
	group.LongHelp = group.ShortHelp + " Replace --localization-id with " + parentFlag + "; other flags are unchanged."
	for _, sub := range group.Subcommands {
		target := replacement + " " + sub.Name
		if sub.FlagSet.Lookup("localization-id") != nil {
			target += " " + parentFlag + " ID"
		}
		d.DeprecateCommand(sub, "asc "+prefix+" placements "+sub.Name, target)
	}
	return group
}

// DeprecateCommand marks cmd deprecated in help and prints a one-line stderr
// warning naming replacement before cmd runs unchanged.
func (d *Deps) DeprecateCommand(cmd *ffcli.Command, old, replacement string) *ffcli.Command {
	notice := "DEPRECATED: use `" + replacement + "`."
	cmd.ShortHelp = notice
	cmd.LongHelp = strings.TrimSpace(notice + "\n\n" + cmd.LongHelp)
	exec := cmd.Exec
	cmd.Exec = func(ctx context.Context, args []string) error {
		fmt.Fprintf(d.IO.ErrOut, "Warning: `%s` is deprecated. Use `%s`.\n", old, replacement)
		return exec(ctx, args)
	}
	return cmd
}
