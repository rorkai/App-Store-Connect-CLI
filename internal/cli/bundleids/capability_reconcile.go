package bundleids

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

type desiredEntitlement struct {
	identifierLinks []asc.CapabilityIdentifierLink
	spec            entitlementCapability
	value           any
	// partlyUnknown names the capability of an ignored entry whose value is not
	// fully known. The file still asks for it, so it is never removed.
	partlyUnknown string
	// skipMissing ignores a portal-only capability the App ID does not list.
	skipMissing bool
}

func newBundleIDsCapabilitiesReconcileCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "reconcile",
		ShortUsage: "asc bundle-ids capabilities reconcile <plan|apply> [flags]",
		ShortHelp:  "Reconcile bundle ID capabilities from an entitlements file.",
		LongHelp: `Reconcile bundle ID capabilities from an entitlements file.

plan shows add, update, keep, unmanaged, and ignored actions. apply requires
--confirm. ignored marks entitlement keys that no bundle ID capability
controls, such as signing, keychain, App Sandbox and Hardened Runtime keys, and
unknown keys skipped with --ignore-unknown; apply leaves them unchanged.

` + capabilityProfilesHelp + `

Identifier linkage is reported separately as unverified because the public API
cannot read group, merchant or container assignments. Apply changes capability
states only; it does not assign identifiers. Use the explicit Developer Portal
web read commands in the receipt to inspect links with the correct team and
Portal resource identity. Do not infer absence from incomplete relationship data.

Existing sub-feature settings, such as broadcast push, are preserved. Removal
requires --allow-remove and only applies to capability types this mapping can add.

The public API lists some capabilities, such as WeatherKit, Time Sensitive
Notifications and Increased Memory Limit, but cannot add them. They are keep when
the App ID already has them. Otherwise the action is needsWebSession with the
"asc web bundle-ids capabilities enable" command that turns them on, and apply
stops before any change until they are on. With --ignore-unknown the action is
ignored with the same command, and apply names them on stderr and changes the
rest. Apple's approval still applies.

Examples:
  asc bundle-ids capabilities reconcile plan --bundle "BUNDLE_ID" --entitlements ./App/App.entitlements
  asc bundle-ids capabilities reconcile apply --bundle "BUNDLE_ID" --entitlements ./App/App.entitlements --confirm`,
	},
		capabilityReconcileCommand(d, "plan", false),
		capabilityReconcileCommand(d, "apply", true),
	)
}

func capabilityReconcileCommand(d *shared.Deps, name string, apply bool) *ffcli.Command {
	fs := d.NewFlagSet(name, flag.ExitOnError)
	bundleID := shared.BindResourceIDFlag(fs, "bundle", "bundleIds", "Bundle ID resource ID or identifier")
	entitlements := fs.String("entitlements", "", "Path to an entitlements plist")
	ignoreUnknown := fs.Bool("ignore-unknown", false, "Ignore entitlement keys this mapping does not know and portal-only capabilities the App ID does not list")
	allowRemove := fs.Bool("allow-remove", false, "Remove mapped capabilities that the entitlements file does not request")
	confirm := false
	if apply {
		fs.BoolVar(&confirm, "confirm", false, "Apply capability changes")
	}
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       name,
		ShortUsage: "asc bundle-ids capabilities reconcile " + name + " --bundle BUNDLE_ID --entitlements PATH",
		ShortHelp:  "Reconcile capabilities from entitlements.",
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			bundleValue := strings.TrimSpace(*bundleID)
			if bundleValue == "" {
				return d.RequiredFlag("--bundle")
			}
			path := strings.TrimSpace(*entitlements)
			if path == "" {
				return d.RequiredFlag("--entitlements")
			}
			if apply {
				if err := d.RequireConfirm(confirm); err != nil {
					return err
				}
			}
			desired, err := readDesiredEntitlements(d, path, *ignoreUnknown)
			if err != nil {
				return err
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("bundle-ids capabilities reconcile: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resolved, err := resolveCapabilityBundleID(requestCtx, client, bundleValue)
			if err != nil {
				return fmt.Errorf("bundle-ids capabilities reconcile: %w", err)
			}
			existing, err := listBundleCapabilities(requestCtx, client, resolved)
			if err != nil {
				return fmt.Errorf("bundle-ids capabilities reconcile: %w", err)
			}
			plan := buildCapabilityReconcilePlan(resolved, desired, existing, *allowRemove)
			if apply {
				printSkippedPortalCapabilities(d, plan)
				err := applyCapabilityReconcilePlan(requestCtx, client, resolved, plan)
				if slices.ContainsFunc(plan.Actions, func(action asc.CapabilityReconcileAction) bool { return action.Status == "applied" }) {
					printCapabilityProfilesNote(d, resolved)
				}
				if err != nil {
					if outputErr := d.PrintOutput(plan, *output.Output, *output.Pretty); outputErr != nil {
						return fmt.Errorf("bundle-ids capabilities reconcile: %w (partial receipt output: %w)", err, outputErr)
					}
					return shared.NewReportedError(fmt.Errorf("bundle-ids capabilities reconcile: %w", err))
				}
			}
			return d.PrintOutput(plan, *output.Output, *output.Pretty)
		},
	}
}

func readDesiredEntitlements(d *shared.Deps, path string, ignoreUnknown bool) ([]desiredEntitlement, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return nil, fmt.Errorf("bundle-ids capabilities reconcile: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("bundle-ids capabilities reconcile: read entitlements: %w", err)
	}
	var raw map[string]any
	if _, err := plist.Unmarshal(data, &raw); err != nil {
		return nil, d.UsageErr(fmt.Errorf("entitlements file is not a plist: %w", err))
	}
	catalog := map[string]entitlementCapability{}
	for _, item := range entitlementCapabilityCatalog() {
		catalog[item.Key] = item
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	selected := make([]desiredEntitlement, 0)
	seen := map[string]int{}
	for _, key := range keys {
		item, ok := catalog[key]
		if !ok {
			if !ignoreUnknown && !needsNoCapability(key) {
				return nil, unknownEntitlementError(d, fmt.Sprintf("unknown entitlement key %q", key))
			}
			selected = append(selected, desiredEntitlement{spec: entitlementCapability{Key: key}, value: raw[key]})
			continue
		}
		requested, err := entitlementValueRequested(d, key, raw[key], item.ValueKind)
		if err != nil {
			return nil, err
		}
		if !requested {
			continue
		}
		if known, unknown := splitEntitlementValues(item, raw[key]); len(unknown) > 0 {
			if !ignoreUnknown {
				return nil, unknownEntitlementError(d, fmt.Sprintf("unknown value %q for entitlement key %q", unknown[0], key))
			}
			selected = append(selected, desiredEntitlement{spec: entitlementCapability{Key: key}, value: unknown, partlyUnknown: item.Capability})
			if len(known) == 0 {
				continue
			}
			raw[key] = known
		}
		if key == "com.apple.developer.default-data-protection" {
			value, ok := raw[key].(string)
			if !ok {
				return nil, d.InvalidUsageError("data protection entitlement must be a string")
			}
			if value == "NSFileProtectionNone" {
				continue
			}
			if _, ok := dataProtectionOptions[value]; !ok {
				return nil, d.InvalidUsageErrorf("unsupported data protection entitlement value %q", value)
			}
		}
		links := unverifiedEntitlementIdentifiers(key, raw[key])
		if item.Capability != "" {
			if index, ok := seen[item.Capability]; ok {
				selected[index].identifierLinks = append(selected[index].identifierLinks, links...)
				// Several entitlement keys can request one ASC capability. Retain
				// the key that also determines its settings, if one is present.
				if item.Settings != nil {
					selected[index].spec = item
					selected[index].value = raw[key]
				}
				continue
			}
			seen[item.Capability] = len(selected)
		}
		selected = append(selected, desiredEntitlement{spec: item, value: raw[key], identifierLinks: links, skipMissing: ignoreUnknown})
	}
	return selected, nil
}

func unknownEntitlementError(d *shared.Deps, problem string) error {
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(
		d.InvalidUsageErrorf("%s; if it needs a capability, find it with \"asc web bundle-ids capabilities list --bundle-id BUNDLE_RESOURCE_ID\", then pass --ignore-unknown to skip it here", problem),
		"The entitlements file has a key or value this capability mapping does not know. Check whether it needs a Developer Portal capability with asc web bundle-ids capabilities list --bundle-id BUNDLE_RESOURCE_ID, then pass --ignore-unknown to skip it.",
	), shared.DiagnosticInvalidInput, "--entitlements")
}

func splitEntitlementValues(item entitlementCapability, value any) (known []any, unknown []string) {
	if len(item.Values) == 0 {
		return nil, nil
	}
	values, _ := entitlementStringArray(value)
	for _, text := range values {
		if slices.Contains(item.Values, text) {
			known = append(known, text)
		} else {
			unknown = append(unknown, text)
		}
	}
	return known, unknown
}

func entitlementValueRequested(d *shared.Deps, key string, value any, kind entitlementValueKind) (bool, error) {
	switch kind {
	case entitlementValueBoolean:
		enabled, ok := value.(bool)
		if !ok {
			return false, d.InvalidUsageErrorf("entitlement %q must be a boolean", key)
		}
		return enabled, nil
	case entitlementValueString:
		text, ok := value.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return false, d.InvalidUsageErrorf("entitlement %q must be a non-empty string", key)
		}
		return true, nil
	case entitlementValueStringArray:
		values, ok := entitlementStringArray(value)
		if !ok {
			return false, d.InvalidUsageErrorf("entitlement %q must be an array of strings", key)
		}
		return len(values) > 0, nil
	default:
		// For catalog entries whose exact value schema has not yet been
		// established, a false Boolean still must not request a capability.
		if enabled, ok := value.(bool); ok && !enabled {
			return false, nil
		}
		return true, nil
	}
}

func buildCapabilityReconcilePlan(bundleID string, desired []desiredEntitlement, existing []asc.Resource[asc.BundleIDCapabilityAttributes], allowRemove bool) *asc.CapabilityReconcilePlan {
	byType := map[string]asc.Resource[asc.BundleIDCapabilityAttributes]{}
	for _, item := range existing {
		byType[strings.ToUpper(item.Attributes.CapabilityType)] = item
	}
	requested := map[string]struct{}{}
	partlyUnknown := map[string]bool{}
	actions := make([]asc.CapabilityReconcileAction, 0)
	for _, item := range desired {
		if capability := item.spec.PortalCapability; capability != "" {
			current, ok := byType[capability]
			if managed := item.spec.ManagedAlternative; !ok && managed != "" {
				if alternative, granted := byType[managed]; granted {
					capability, current, ok = managed, alternative, true
				}
			}
			requested[capability] = struct{}{}
			missing := "needsWebSession"
			if item.skipMissing {
				missing = "ignored"
			}
			action := asc.CapabilityReconcileAction{Action: missing, Capability: capability, Entitlement: item.spec.Key, Error: item.spec.PortalNote}
			if ok {
				action = asc.CapabilityReconcileAction{Action: "keep", Capability: capability, Entitlement: item.spec.Key, CapabilityID: current.ID, Settings: current.Attributes.Settings}
			} else if quotedBundleID, ok := shared.ShellQuote(bundleID); ok {
				action.Command = "asc web bundle-ids capabilities enable --capability " + capability + " --bundle-id " + quotedBundleID + " --confirm"
			} else {
				action.Error = "bundle ID cannot be safely rendered in a shell command"
			}
			actions = append(actions, action)
			continue
		}
		if item.spec.Capability == "" {
			partlyUnknown[item.partlyUnknown] = true
			actions = append(actions, asc.CapabilityReconcileAction{Action: "ignored", Entitlement: item.spec.Key})
			continue
		}
		requested[item.spec.Capability] = struct{}{}
		var desiredSettings []asc.CapabilitySetting
		if item.spec.Settings != nil {
			desiredSettings = item.spec.Settings(item.value)
		}
		current, ok := byType[item.spec.Capability]
		if !ok {
			actions = append(actions, asc.CapabilityReconcileAction{Action: "add", Capability: item.spec.Capability, Entitlement: item.spec.Key, Settings: append(desiredSettings, item.spec.AddSettings...)})
			continue
		}
		merged, changed := mergeCapabilitySettings(current.Attributes.Settings, desiredSettings)
		action := "keep"
		if changed {
			action = "update"
		}
		actions = append(actions, asc.CapabilityReconcileAction{Action: action, Capability: item.spec.Capability, Entitlement: item.spec.Key, CapabilityID: current.ID, Settings: merged})
	}
	for _, item := range existing {
		capability := strings.ToUpper(item.Attributes.CapabilityType)
		if _, ok := requested[capability]; ok {
			continue
		}
		action := "unmanaged"
		if allowRemove && mappedCapability(capability) && !partlyUnknown[capability] {
			action = "remove"
		}
		actions = append(actions, asc.CapabilityReconcileAction{Action: action, Capability: capability, CapabilityID: item.ID})
	}
	sort.SliceStable(actions, func(i, j int) bool {
		if actions[i].Action != actions[j].Action {
			return actions[i].Action < actions[j].Action
		}
		return actions[i].Capability+actions[i].Entitlement < actions[j].Capability+actions[j].Entitlement
	})
	plan := &asc.CapabilityReconcilePlan{BundleID: bundleID, Actions: actions}
	for _, item := range desired {
		plan.IdentifierLinks = append(plan.IdentifierLinks, item.identifierLinks...)
	}
	return plan
}

func resolveCapabilityBundleID(ctx context.Context, client *asc.Client, value string) (string, error) {
	bundle, err := client.GetBundleID(ctx, value)
	if err == nil {
		if bundle == nil || bundle.Data.ID == "" {
			return "", fmt.Errorf("bundle ID lookup returned no resource ID: %s", value)
		}
		return bundle.Data.ID, nil
	}
	if !asc.IsNotFound(err) {
		return "", err
	}
	resp, err := shared.FindUniqueBundleID(ctx, client, value, "--bundle")
	if errors.Is(err, shared.ErrBundleIDNotFound) {
		hint := fmt.Sprintf("No bundle ID has the resource ID or identifier %q. List them with asc bundle-ids list --paginate, then rerun with --bundle set to a data[].id or attributes.identifier.", value)
		const recovery = "No bundle ID has this resource ID or identifier. List them with asc bundle-ids list --paginate and pass a data[].id or attributes.identifier as --bundle."
		return "", shared.WithDiagnostic(shared.WithRecoveryHints(shared.NewErrorWithCause(err, asc.ErrNotFound), hint, recovery), shared.DiagnosticResourceNotFound, "--bundle")
	}
	if err != nil {
		return "", err
	}
	return resp.Data.ID, nil
}

func listBundleCapabilities(ctx context.Context, client *asc.Client, bundleID string) ([]asc.Resource[asc.BundleIDCapabilityAttributes], error) {
	first, err := client.GetBundleIDCapabilities(ctx, bundleID)
	if err != nil {
		return nil, err
	}
	paginated, err := asc.PaginateAll(ctx, first, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetBundleIDCapabilities(ctx, bundleID, asc.NextURL[asc.BundleIDCapabilitiesOption](nextURL))
	})
	if err != nil {
		return nil, err
	}
	resp, ok := paginated.(*asc.BundleIDCapabilitiesResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected capabilities response")
	}
	return resp.Data, nil
}

// printSkippedPortalCapabilities names the portal-only capabilities that
// --ignore-unknown left off.
func printSkippedPortalCapabilities(d *shared.Deps, plan *asc.CapabilityReconcilePlan) {
	var skipped []string
	for _, action := range plan.Actions {
		if action.Action == "ignored" && action.Capability != "" {
			skipped = append(skipped, action.Capability)
		}
	}
	if len(skipped) > 0 {
		fmt.Fprintf(d.IO.ErrOut, "Warning: --ignore-unknown skipped capabilities the App ID does not list: %s. Turn each on with the command in its action, or in the Developer Portal.\n", strings.Join(skipped, ", "))
	}
}

func applyCapabilityReconcilePlan(ctx context.Context, client *asc.Client, bundleID string, plan *asc.CapabilityReconcilePlan) error {
	var portalOnly []string
	for index := range plan.Actions {
		action := &plan.Actions[index]
		if action.Action != "needsWebSession" {
			continue
		}
		action.Status = "failed"
		if action.Command != "" {
			action.Error = strings.TrimSpace(action.Error + " Requires a web session; run " + action.Command)
		}
		portalOnly = append(portalOnly, action.Entitlement+": "+action.Error)
	}
	if len(portalOnly) > 0 {
		return fmt.Errorf("nothing was changed; enable these capabilities in the Developer Portal first:\n%s", strings.Join(portalOnly, "\n"))
	}
	for index := range plan.Actions {
		action := &plan.Actions[index]
		var err error
		switch action.Action {
		case "add":
			var created *asc.BundleIDCapabilityResponse
			created, err = client.CreateBundleIDCapability(ctx, bundleID, asc.BundleIDCapabilityCreateAttributes{CapabilityType: action.Capability, Settings: action.Settings})
			if err == nil && created != nil {
				action.CapabilityID = created.Data.ID
			}
		case "update":
			_, err = client.UpdateBundleIDCapability(ctx, action.CapabilityID, asc.BundleIDCapabilityUpdateAttributes{CapabilityType: action.Capability, Settings: action.Settings})
		case "remove":
			err = client.DeleteBundleIDCapability(ctx, action.CapabilityID)
		default:
			continue
		}
		if err != nil {
			action.Status = "failed"
			action.Error = err.Error()
			return err
		}
		action.Status = "applied"
	}
	return nil
}
