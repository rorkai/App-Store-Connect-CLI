package apps

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const defaultAppRegistryPath = ".asc/app-registry.json"

type appRegistryFile struct {
	Apps []appRegistryEntry `json:"apps"`

	unknown map[string]json.RawMessage
}

func (f *appRegistryFile) UnmarshalJSON(data []byte) error {
	type fields appRegistryFile
	return decodeKeepingUnknownFields(data, (*fields)(f), &f.unknown)
}

func (f appRegistryFile) MarshalJSON() ([]byte, error) {
	type fields appRegistryFile
	return encodeWithUnknownFields(fields(f), f.unknown)
}

type appRegistryEntry struct {
	Key           string   `json:"key"`
	Name          string   `json:"name"`
	ASCAppID      string   `json:"asc_app_id"`
	BundleID      string   `json:"bundle_id"`
	Platform      *string  `json:"platform"`
	PrimaryLocale string   `json:"primary_locale"`
	RepoPath      *string  `json:"repo_path"`
	GA4PropertyID *string  `json:"ga4_property_id"`
	Aliases       []string `json:"aliases"`

	unknown map[string]json.RawMessage
}

func (e *appRegistryEntry) UnmarshalJSON(data []byte) error {
	type fields appRegistryEntry
	return decodeKeepingUnknownFields(data, (*fields)(e), &e.unknown)
}

func (e appRegistryEntry) MarshalJSON() ([]byte, error) {
	type fields appRegistryEntry
	return encodeWithUnknownFields(fields(e), e.unknown)
}

// decodeKeepingUnknownFields decodes data into known and puts the properties
// known has no field for into unknown, so a rewrite of the operator's file
// keeps what they added to it.
func decodeKeepingUnknownFields(data []byte, known any, unknown *map[string]json.RawMessage) error {
	if err := json.Unmarshal(data, known); err != nil {
		return err
	}
	encoded, err := json.Marshal(known)
	if err != nil {
		return err
	}
	var names, all map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &names); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	maps.DeleteFunc(all, func(name string, _ json.RawMessage) bool {
		for known := range names {
			if strings.EqualFold(known, name) {
				return true
			}
		}
		return false
	})
	*unknown = all
	return nil
}

func encodeWithUnknownFields(known any, unknown map[string]json.RawMessage) ([]byte, error) {
	encoded, err := json.Marshal(known)
	if err != nil || len(unknown) == 0 {
		return encoded, err
	}
	extra, err := json.Marshal(unknown)
	if err != nil {
		return nil, err
	}
	return append(append(encoded[:len(encoded)-1], ','), extra[1:]...), nil
}

type appRegistryPullResult struct {
	Path      string           `json:"path"`
	DryRun    bool             `json:"dryRun"`
	Total     int              `json:"total"`
	Created   int              `json:"created"`
	Updated   int              `json:"updated"`
	Unchanged int              `json:"unchanged"`
	Preserved int              `json:"preserved"`
	Pruned    int              `json:"pruned"`
	Registry  *appRegistryFile `json:"registry,omitempty"`
}

// newAppsRegistryCommand returns the local app registry subtree.
func newAppsRegistryCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "apps registry",
		Name:        "registry",
		ShortUsage:  "asc apps registry <subcommand> [flags]",
		ShortHelp:   "Manage a local app registry for automation.",
		LongHelp: `Manage a local app registry for automation.

The registry mirrors App Store Connect app identity fields and preserves
local-only automation fields such as repo paths, analytics IDs, aliases, and
platform hints.

Examples:
  asc apps registry pull
  asc apps registry pull --path ".asc/app-registry.json"
  asc apps registry pull --path "/Users/me/clawd/config/app_registry.json" --dry-run
  asc apps registry pull --prune-missing --dry-run`,
	},
		newAppsRegistryPullCommand(d),
	)
}

// newAppsRegistryPullCommand returns the app registry pull subcommand.
func newAppsRegistryPullCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("apps registry pull", flag.ExitOnError)

	path := fs.String("path", defaultAppRegistryPath, "Registry JSON path")
	dryRun := fs.Bool("dry-run", false, "Preview the merged registry without writing it")
	pruneMissing := fs.Bool("prune-missing", false, "Remove local registry entries not returned by App Store Connect")
	confirm := fs.Bool("confirm", false, "Confirm pruning local registry entries")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "pull",
		ShortUsage: "asc apps registry pull [--path PATH] [--dry-run] [--prune-missing --confirm] [flags]",
		ShortHelp:  "Pull App Store Connect apps into a local registry.",
		LongHelp: `Pull App Store Connect apps into a local registry.

The command fetches all apps available to the configured API key, updates ASC
identity fields, and preserves local-only fields by asc_app_id. By default,
entries not returned by App Store Connect are kept to avoid accidental data
loss when using a limited API key. Use --prune-missing --confirm to remove them.

Examples:
  asc apps registry pull
  asc apps registry pull --dry-run --output json
  asc apps registry pull --path "/Users/me/clawd/config/app_registry.json"
  asc apps registry pull --path ".asc/app-registry.json" --prune-missing --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			return appsRegistryPull(d, ctx, appsRegistryPullOptions{
				Path:         *path,
				DryRun:       *dryRun,
				PruneMissing: *pruneMissing,
				Confirm:      *confirm,
				Output:       *output.Output,
				Pretty:       *output.Pretty,
			})
		},
	}
}

type appsRegistryPullOptions struct {
	Path         string
	DryRun       bool
	PruneMissing bool
	Confirm      bool
	Output       string
	Pretty       bool
}

func appsRegistryPull(d *shared.Deps, ctx context.Context, opts appsRegistryPullOptions) error {
	path := strings.TrimSpace(opts.Path)
	if path == "" {
		return d.RequiredFlagError("--path", "--path is required")
	}
	if opts.PruneMissing && !opts.DryRun && !opts.Confirm {
		return d.MissingUsageError("--confirm is required with --prune-missing unless --dry-run is set")
	}
	output, err := shared.ValidateOutputFormat(opts.Output, opts.Pretty)
	if err != nil {
		return d.UsageErr(err)
	}
	opts.Output = output

	if _, err := readAppRegistry(d, path); err != nil {
		return fmt.Errorf("apps registry pull: %w", err)
	}

	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("apps registry pull: %w", err)
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	response, err := d.PaginateWithSpinner(
		requestCtx,
		func(ctx context.Context) (asc.PaginatedResponse, error) {
			return client.GetApps(ctx, asc.Limit[asc.AppsOption](200), asc.WithAppsSort("name"))
		},
		func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetApps(ctx, asc.NextURL[asc.AppsOption](nextURL))
		},
	)
	if err != nil {
		return fmt.Errorf("apps registry pull: failed to fetch apps: %w", err)
	}

	appsResponse, ok := response.(*asc.AppsResponse)
	if !ok {
		return fmt.Errorf("apps registry pull: unexpected apps response type %T", response)
	}

	// Read the file again: it can have been edited while the apps were fetched.
	existing, err := readAppRegistry(d, path)
	if err != nil {
		return fmt.Errorf("apps registry pull: %w", err)
	}
	result, registry, err := mergeAppRegistry(existing, appsResponse.Data, opts.PruneMissing)
	if err != nil {
		return fmt.Errorf("apps registry pull: %w", err)
	}
	result.Path = path
	result.DryRun = opts.DryRun
	if opts.DryRun {
		result.Registry = &registry
	}

	if !opts.DryRun {
		if err := writeAppRegistry(d, path, registry); err != nil {
			return fmt.Errorf("apps registry pull: failed to write registry: %w", err)
		}
	}

	return printAppRegistryPullResult(d, &result, opts.Output, opts.Pretty)
}

// appRegistryRoot anchors registry reads and writes to a trusted root so the
// registry file, its parent directories, and its staging file cannot redirect
// through symlinks. Paths under the working directory, including the default
// .asc/app-registry.json, are anchored to the working directory; a path the
// operator placed outside it is anchored to its own parent.
func appRegistryRoot(d *shared.Deps, path string) (rootfs.Root, string, error) {
	absolute, err := d.Abs(path)
	if err != nil {
		return rootfs.Root{}, "", err
	}
	if cwd, cwdErr := d.Getwd(); cwdErr == nil {
		if root, rootErr := rootfs.New(cwd); rootErr == nil {
			if relative, relErr := filepath.Rel(root.Path(), absolute); relErr == nil &&
				relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				return root, relative, nil
			}
			_ = root.Close()
		}
	}
	root, err := rootfs.New(filepath.Dir(absolute))
	if err != nil {
		return rootfs.Root{}, "", err
	}
	return root, filepath.Base(absolute), nil
}

func readAppRegistry(d *shared.Deps, path string) (appRegistryFile, error) {
	root, name, err := appRegistryRoot(d, path)
	if err != nil {
		return appRegistryFile{}, err
	}
	defer root.Close()
	data, err := root.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return appRegistryFile{}, nil
	}
	if err != nil {
		return appRegistryFile{}, err
	}

	var registry appRegistryFile
	if err := json.Unmarshal(data, &registry); err != nil {
		return appRegistryFile{}, fmt.Errorf("invalid registry JSON %q: %w", path, err)
	}
	normalizeRegistryEntries(registry.Apps)
	return registry, nil
}

func writeAppRegistry(d *shared.Deps, path string, registry appRegistryFile) error {
	data, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	root, name, err := appRegistryRoot(d, path)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFile(name, data, 0o600)
}

func mergeAppRegistry(existing appRegistryFile, resources []asc.Resource[asc.AppAttributes], pruneMissing bool) (appRegistryPullResult, appRegistryFile, error) {
	normalizeRegistryEntries(existing.Apps)
	if err := validateUniqueRegistryKeys(existing.Apps); err != nil {
		return appRegistryPullResult{}, appRegistryFile{}, err
	}
	if err := validateUniqueRegistryASCAppIDs(existing.Apps); err != nil {
		return appRegistryPullResult{}, appRegistryFile{}, err
	}
	if err := validateUniqueASCResources(resources); err != nil {
		return appRegistryPullResult{}, appRegistryFile{}, err
	}

	existingByID := make(map[string]appRegistryEntry, len(existing.Apps))
	for _, app := range existing.Apps {
		if strings.TrimSpace(app.ASCAppID) == "" {
			continue
		}
		existingByID[app.ASCAppID] = app
	}

	sort.Slice(resources, func(i, j int) bool {
		left := resources[i]
		right := resources[j]
		leftName := strings.ToLower(strings.TrimSpace(left.Attributes.Name))
		rightName := strings.ToLower(strings.TrimSpace(right.Attributes.Name))
		if leftName != rightName {
			return leftName < rightName
		}
		return left.ID < right.ID
	})

	usedKeys := make(map[string]struct{}, len(existing.Apps)+len(resources))
	for _, app := range existing.Apps {
		if key := strings.TrimSpace(app.Key); key != "" {
			usedKeys[key] = struct{}{}
		}
	}

	seenASCIDs := make(map[string]struct{}, len(resources))
	merged := make([]appRegistryEntry, 0, len(existing.Apps)+len(resources))
	result := appRegistryPullResult{}

	for _, resource := range resources {
		appID := strings.TrimSpace(resource.ID)
		if appID == "" {
			continue
		}
		seenASCIDs[appID] = struct{}{}

		existingApp, found := existingByID[appID]
		before := existingApp
		if !found {
			existingApp = appRegistryEntry{
				Key:           uniqueAppRegistryKey(slugifyAppRegistryKey(resource.Attributes.Name, appID), usedKeys),
				ASCAppID:      appID,
				Platform:      nil,
				RepoPath:      nil,
				GA4PropertyID: nil,
				Aliases:       []string{},
			}
			result.Created++
		} else if strings.TrimSpace(existingApp.Key) == "" {
			existingApp.Key = uniqueAppRegistryKey(slugifyAppRegistryKey(resource.Attributes.Name, appID), usedKeys)
		}

		mergedApp := existingApp
		mergedApp.Name = strings.TrimSpace(resource.Attributes.Name)
		mergedApp.ASCAppID = appID
		mergedApp.BundleID = strings.TrimSpace(resource.Attributes.BundleID)
		mergedApp.PrimaryLocale = strings.TrimSpace(resource.Attributes.PrimaryLocale)
		normalizeRegistryEntry(&mergedApp)

		if found {
			if reflect.DeepEqual(before, mergedApp) {
				result.Unchanged++
			} else {
				result.Updated++
			}
		}
		merged = append(merged, mergedApp)
		usedKeys[mergedApp.Key] = struct{}{}
	}

	for _, app := range existing.Apps {
		if _, seen := seenASCIDs[app.ASCAppID]; seen {
			continue
		}
		if pruneMissing {
			result.Pruned++
			continue
		}
		merged = append(merged, app)
		result.Preserved++
	}

	sortAppRegistryEntries(merged)
	result.Total = len(merged)
	return result, appRegistryFile{Apps: merged, unknown: existing.unknown}, nil
}

func validateUniqueRegistryKeys(apps []appRegistryEntry) error {
	seen := make(map[string]struct{}, len(apps))
	for _, app := range apps {
		key := strings.TrimSpace(app.Key)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			return fmt.Errorf("registry contains duplicate key %q", key)
		}
		seen[key] = struct{}{}
	}
	return nil
}

func validateUniqueRegistryASCAppIDs(apps []appRegistryEntry) error {
	seen := make(map[string]struct{}, len(apps))
	for _, app := range apps {
		appID := strings.TrimSpace(app.ASCAppID)
		if appID == "" {
			continue
		}
		if _, ok := seen[appID]; ok {
			return fmt.Errorf("registry contains duplicate asc_app_id %q", appID)
		}
		seen[appID] = struct{}{}
	}
	return nil
}

func validateUniqueASCResources(resources []asc.Resource[asc.AppAttributes]) error {
	seen := make(map[string]struct{}, len(resources))
	for _, resource := range resources {
		appID := strings.TrimSpace(resource.ID)
		if appID == "" {
			continue
		}
		if _, ok := seen[appID]; ok {
			return fmt.Errorf("app store connect returned duplicate app id %q", appID)
		}
		seen[appID] = struct{}{}
	}
	return nil
}

func normalizeRegistryEntries(entries []appRegistryEntry) {
	for i := range entries {
		normalizeRegistryEntry(&entries[i])
	}
}

func normalizeRegistryEntry(entry *appRegistryEntry) {
	entry.Key = strings.TrimSpace(entry.Key)
	entry.Name = strings.TrimSpace(entry.Name)
	entry.ASCAppID = strings.TrimSpace(entry.ASCAppID)
	entry.BundleID = strings.TrimSpace(entry.BundleID)
	entry.PrimaryLocale = strings.TrimSpace(entry.PrimaryLocale)
	entry.Platform = trimOptionalString(entry.Platform)
	entry.RepoPath = trimOptionalString(entry.RepoPath)
	entry.GA4PropertyID = trimOptionalString(entry.GA4PropertyID)
	if entry.Aliases == nil {
		entry.Aliases = []string{}
	}
	for j := range entry.Aliases {
		entry.Aliases[j] = strings.TrimSpace(entry.Aliases[j])
	}
}

func trimOptionalString(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func sortAppRegistryEntries(entries []appRegistryEntry) {
	sort.Slice(entries, func(i, j int) bool {
		left := entries[i]
		right := entries[j]
		leftName := strings.ToLower(strings.TrimSpace(left.Name))
		rightName := strings.ToLower(strings.TrimSpace(right.Name))
		if leftName != rightName {
			return leftName < rightName
		}
		if left.ASCAppID != right.ASCAppID {
			return left.ASCAppID < right.ASCAppID
		}
		return left.Key < right.Key
	})
}

func slugifyAppRegistryKey(name string, appID string) string {
	var builder strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			builder.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && builder.Len() > 0 {
				builder.WriteByte('-')
				lastDash = true
			}
		}
	}

	key := strings.Trim(builder.String(), "-")
	if key == "" {
		key = "app-" + strings.TrimSpace(appID)
	}
	return key
}

func uniqueAppRegistryKey(base string, used map[string]struct{}) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "app"
	}
	if _, exists := used[base]; !exists {
		used[base] = struct{}{}
		return base
	}
	for i := 2; ; i++ {
		candidate := base + "-" + strconv.Itoa(i)
		if _, exists := used[candidate]; !exists {
			used[candidate] = struct{}{}
			return candidate
		}
	}
}

func printAppRegistryPullResult(d *shared.Deps, result *appRegistryPullResult, format string, pretty bool) error {
	return d.PrintOutputWithRenderers(
		result,
		format,
		pretty,
		func() error { return renderAppRegistryPullResult(d, result, false) },
		func() error { return renderAppRegistryPullResult(d, result, true) },
	)
}

func renderAppRegistryPullResult(d *shared.Deps, result *appRegistryPullResult, markdown bool) error {
	if result == nil {
		return fmt.Errorf("registry pull result is nil")
	}

	headers := []string{"Path", "Dry Run", "Total", "Created", "Updated", "Unchanged", "Preserved", "Pruned"}
	rows := [][]string{{
		result.Path,
		strconv.FormatBool(result.DryRun),
		strconv.Itoa(result.Total),
		strconv.Itoa(result.Created),
		strconv.Itoa(result.Updated),
		strconv.Itoa(result.Unchanged),
		strconv.Itoa(result.Preserved),
		strconv.Itoa(result.Pruned),
	}}

	if markdown {
		asc.RenderMarkdownTo(d.IO.Out, headers, rows)
		return nil
	}
	asc.RenderTableTo(d.IO.Out, headers, rows)
	return nil
}
