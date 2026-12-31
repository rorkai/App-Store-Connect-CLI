package web

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var listWebAppBundlesFn = func(ctx context.Context, client *webcore.Client) (*webcore.AppBundlesListResponse, error) {
	return client.ListAppBundles(ctx)
}

var getWebAppBundleFn = func(ctx context.Context, client *webcore.Client, bundleID string) (*webcore.AppBundleDetail, error) {
	return client.GetAppBundle(ctx, bundleID)
}

var createWebAppBundleFn = func(ctx context.Context, client *webcore.Client, name, sku string, appIDs []string, priceTier string) (*webcore.AppBundleDetail, error) {
	return client.CreateAppBundle(ctx, name, sku, appIDs, priceTier)
}

var listWebAppBundleEligibleAppsFn = func(ctx context.Context, client *webcore.Client) (*webcore.AppBundleEligibleAppsResponse, error) {
	return client.ListAppBundleEligibleApps(ctx)
}

var setWebAppBundleAppsFn = func(ctx context.Context, client *webcore.Client, bundleID string, appIDs []string) (*asc.WebAppBundleAppsResult, error) {
	return client.SetAppBundleApps(ctx, bundleID, appIDs)
}

var submitWebAppBundleFn = func(ctx context.Context, client *webcore.Client, bundleID string) (*asc.WebAppBundleReviewResult, error) {
	return client.SubmitAppBundle(ctx, bundleID)
}

var removeWebAppBundleFromReviewFn = func(ctx context.Context, client *webcore.Client, bundleID string) (*asc.WebAppBundleReviewResult, error) {
	return client.RemoveAppBundleFromReview(ctx, bundleID)
}

// newWebAppBundlesCommand returns the app bundles command group.
func newWebAppBundlesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web app-bundles",
		Name:        "app-bundles",
		ShortUsage:  "asc web app-bundles <subcommand> [flags]",
		ShortHelp:   "Inspect and edit App Store app bundles via web sessions.",
		LongHelp: `WEB SESSION WORKFLOWS

Inspect and edit App Store app bundles, the sets of apps sold together. The
public App Store Connect API has no app bundle resources.

Examples:
  asc web app-bundles list
  asc web app-bundles view --id "BUNDLE_ID" --output table
  asc web app-bundles apps eligible --output table
  asc web app-bundles create --name "My Bundle" --sku "MY_BUNDLE" --apps "APP_ID_1,APP_ID_2" --confirm
  asc web app-bundles apps set --id "BUNDLE_ID" --apps "APP_ID_1,APP_ID_2" --confirm
  asc web app-bundles submit --id "BUNDLE_ID" --confirm
  asc web app-bundles remove-from-review --id "BUNDLE_ID" --confirm`,
	},
		newWebAppBundlesListCommand(d),
		newWebAppBundlesViewCommand(d),
		newWebAppBundlesCreateCommand(d),
		newWebAppBundlesAppsCommand(d),
		webAppBundleReviewCommand(d, "submit", "Submit an app bundle for App Review.", "Submit an app bundle for App Review. Apple must offer this: canSubmit in\nasc web app-bundles view has to be true. Reading the bundle back confirms the\nnew state.", submitWebAppBundleFn),
		webAppBundleReviewCommand(d, "remove-from-review", "Remove an app bundle from App Review.", "Remove a submitted app bundle from App Review so it can be edited. Apple must\noffer this: canRemoveFromReview in asc web app-bundles view has to be true.\nReading the bundle back confirms the new state.", removeWebAppBundleFromReviewFn),
	)
}

// newWebAppBundlesListCommand lists app bundles using the internal web API.
func newWebAppBundlesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web app-bundles list", flag.ExitOnError)
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc web app-bundles list [flags]",
		ShortHelp:  "List app bundles and their review status.",
		LongHelp: `List every app bundle the web session can see, with its platforms and review
status. All pages are always fetched.

Examples:
  asc web app-bundles list
  asc web app-bundles list --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, "web app-bundles list")
			}

			result, err := listWebAppBundlesFn(requestCtx, newWebClientFn(session))
			if err != nil {
				return withWebAuthHint(err, "web app-bundles list")
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderAppBundles(d.IO.Out, result, asc.RenderTableTo) },
				func() error { return renderAppBundles(d.IO.Out, result, asc.RenderMarkdownTo) },
			)
		},
	}
}

// newWebAppBundlesViewCommand shows one bundle and its member apps.
func newWebAppBundlesViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web app-bundles view", flag.ExitOnError)
	id := fs.String("id", "", "App bundle ID")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc web app-bundles view --id BUNDLE_ID [flags]",
		ShortHelp:  "View an app bundle's status and member apps.",
		LongHelp: `View an app bundle's status, sale state, and member apps in display order.

Examples:
  asc web app-bundles view --id "BUNDLE_ID"
  asc web app-bundles view --id "BUNDLE_ID" --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			bundleID := strings.TrimSpace(*id)
			if bundleID == "" {
				return d.RequiredFlagError("--id", "--id is required")
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, "web app-bundles view")
			}

			result, err := getWebAppBundleFn(requestCtx, newWebClientFn(session), bundleID)
			if err != nil {
				return withWebAuthHint(err, "web app-bundles view")
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderAppBundleDetail(d.IO.Out, result, asc.RenderTableTo) },
				func() error { return renderAppBundleDetail(d.IO.Out, result, asc.RenderMarkdownTo) },
			)
		},
	}
}

// newWebAppBundlesCreateCommand creates an app bundle.
func newWebAppBundlesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web app-bundles create", flag.ExitOnError)
	name := fs.String("name", "", "Bundle name in the primary locale")
	sku := fs.String("sku", "", "Bundle SKU, unique in your account")
	apps := shared.OnceCSVFlag(fs, "apps", "", "Comma-separated app IDs, in the order they should appear")
	priceTier := fs.String("price-tier", "", "Price tier stem (default: the first tier Apple marks compatible with the apps)")
	confirm := fs.Bool("confirm", false, "Confirm creating the bundle (required)")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc web app-bundles create --name NAME --sku SKU --apps APP_ID,APP_ID --confirm [flags]",
		ShortHelp:  "Create an app bundle.",
		LongHelp: `Create an app bundle of approved apps, the way Apple's bundle page does. The
first app is the primary app. Apple fills the primary locale, metadata, and
compatible price tiers from the apps. The new bundle is not cleared for sale,
and Apple offers no way to delete a bundle.

Examples:
  asc web app-bundles apps eligible --output table
  asc web app-bundles create --name "My Bundle" --sku "MY_BUNDLE" --apps "APP_ID_1,APP_ID_2" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*name) == "" {
				return d.RequiredFlagError("--name", "--name is required")
			}
			if strings.TrimSpace(*sku) == "" {
				return d.RequiredFlagError("--sku", "--sku is required")
			}
			if err := d.RejectBlankFlags(fs, "price-tier"); err != nil {
				return err
			}
			appIDs, err := parseAppBundleAppIDs(*apps)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, "web app-bundles create")
			}

			result, err := createWebAppBundleFn(requestCtx, newWebClientFn(session), *name, *sku, appIDs, *priceTier)
			if err != nil {
				if webChangeOutcomeUnknown(err) {
					const hint = "Check whether the bundle exists with asc web app-bundles list before running the create again."
					return shared.WithRecoveryHints(
						&shared.MutationOutcomeUnknownError{Err: fmt.Errorf("web app-bundles create outcome is unknown; Apple may have created the bundle: %w", err)},
						hint, hint,
					)
				}
				return withWebAuthHint(fmt.Errorf("web app-bundles create failed: %w", err), "web app-bundles create")
			}
			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderAppBundleDetail(d.IO.Out, result, asc.RenderTableTo) },
				func() error { return renderAppBundleDetail(d.IO.Out, result, asc.RenderMarkdownTo) },
			)
		},
	}
}

// newWebAppBundlesAppsCommand returns the bundle membership command group.
func newWebAppBundlesAppsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web app-bundles apps",
		Name:        "apps",
		ShortUsage:  "asc web app-bundles apps <subcommand> [flags]",
		ShortHelp:   "Add, remove, or reorder the apps in a bundle.",
		LongHelp: `Add, remove, or reorder the apps in a bundle.

Examples:
  asc web app-bundles apps eligible
  asc web app-bundles apps set --id "BUNDLE_ID" --apps "APP_ID_1,APP_ID_2" --confirm`,
	},
		newWebAppBundlesAppsEligibleCommand(d),
		newWebAppBundlesAppsSetCommand(d),
	)
}

// newWebAppBundlesAppsEligibleCommand lists apps Apple offers for bundles.
func newWebAppBundlesAppsEligibleCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web app-bundles apps eligible", flag.ExitOnError)
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "eligible",
		ShortUsage: "asc web app-bundles apps eligible [flags]",
		ShortHelp:  "List the iOS and macOS apps that can join a bundle.",
		LongHelp: `List the iOS and macOS apps Apple offers for adding to an app bundle.

Examples:
  asc web app-bundles apps eligible
  asc web app-bundles apps eligible --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, "web app-bundles apps eligible")
			}

			result, err := listWebAppBundleEligibleAppsFn(requestCtx, newWebClientFn(session))
			if err != nil {
				return withWebAuthHint(err, "web app-bundles apps eligible")
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderAppBundleEligibleApps(d.IO.Out, result, asc.RenderTableTo) },
				func() error { return renderAppBundleEligibleApps(d.IO.Out, result, asc.RenderMarkdownTo) },
			)
		},
	}
}

// newWebAppBundlesAppsSetCommand replaces a bundle's member apps.
func newWebAppBundlesAppsSetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web app-bundles apps set", flag.ExitOnError)
	id := fs.String("id", "", "App bundle ID")
	apps := shared.OnceCSVFlag(fs, "apps", "", "Comma-separated app IDs, in the order they should appear")
	shared.ReplacingListFlags(fs, "apps")
	confirm := fs.Bool("confirm", false, "Confirm changing the bundle's apps (required)")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "set",
		ShortUsage: "asc web app-bundles apps set --id BUNDLE_ID --apps APP_ID,APP_ID --confirm [flags]",
		ShortHelp:  "Set a bundle's apps and their order.",
		LongHelp: `Set the apps in a bundle, in the order given. List every app the bundle should
keep: leaving one out removes it, and a new ID adds it. The first app is the
primary app, so moving it can change metadata Apple derives from it, such as the
copyright. Reading the bundle back confirms the change, and a matching list
sends nothing.

Apple only allows adding or removing apps until the bundle is approved. After
that the order can still change. Remove a bundle from review before editing it.

Examples:
  asc web app-bundles apps set --id "BUNDLE_ID" --apps "APP_ID_2,APP_ID_1" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			bundleID := strings.TrimSpace(*id)
			if bundleID == "" {
				return d.RequiredFlagError("--id", "--id is required")
			}
			appIDs, err := parseAppBundleAppIDs(*apps)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, "web app-bundles apps set")
			}

			result, err := setWebAppBundleAppsFn(requestCtx, newWebClientFn(session), bundleID, appIDs)
			if err != nil {
				return withWebAuthHint(fmt.Errorf("web app-bundles apps set failed: %w", err), "web app-bundles apps set")
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func webAppBundleReviewCommand(d *shared.Deps, name, shortHelp, longHelp string, run func(context.Context, *webcore.Client, string) (*asc.WebAppBundleReviewResult, error)) *ffcli.Command {
	commandName := "web app-bundles " + name
	fs := d.NewFlagSet(commandName, flag.ExitOnError)
	id := fs.String("id", "", "App bundle ID")
	confirm := fs.Bool("confirm", false, "Confirm this review change (required)")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       name,
		ShortUsage: "asc " + commandName + " --id BUNDLE_ID --confirm [flags]",
		ShortHelp:  shortHelp,
		LongHelp:   longHelp + "\n\nExamples:\n  asc " + commandName + ` --id "BUNDLE_ID" --confirm`,
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			bundleID := strings.TrimSpace(*id)
			if bundleID == "" {
				return d.RequiredFlagError("--id", "--id is required")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, commandName)
			}

			result, err := run(requestCtx, newWebClientFn(session), bundleID)
			if err != nil {
				return withWebAuthHint(fmt.Errorf("%s failed: %w", commandName, err), commandName)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func parseAppBundleAppIDs(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, &shared.MissingFlagError{Flag: "--apps"}
	}
	var ids []string
	for part := range strings.SplitSeq(raw, ",") {
		id := strings.TrimSpace(part)
		parsed, err := strconv.ParseUint(id, 10, 64)
		if err != nil || strconv.FormatUint(parsed, 10) != id {
			return nil, fmt.Errorf("--apps must contain numeric app IDs, got %q", id)
		}
		if slices.Contains(ids, id) {
			return nil, fmt.Errorf("--apps lists app %s twice", id)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func renderAppBundles(w io.Writer, result *webcore.AppBundlesListResponse, render func(io.Writer, []string, [][]string)) error {
	rows := make([][]string, 0, len(result.Data))
	for _, bundle := range result.Data {
		rows = append(rows, []string{
			shared.OrNA(bundle.ID),
			shared.OrNA(bundle.Name),
			shared.OrNA(strings.Join(bundle.Platforms, ",")),
			shared.OrNA(bundle.Status),
		})
	}
	render(w, []string{"ID", "Name", "Platforms", "Status"}, rows)
	return nil
}

func renderAppBundleEligibleApps(w io.Writer, result *webcore.AppBundleEligibleAppsResponse, render func(io.Writer, []string, [][]string)) error {
	rows := make([][]string, 0, len(result.Data))
	for _, app := range result.Data {
		rows = append(rows, []string{shared.OrNA(app.ID), shared.OrNA(app.Name)})
	}
	render(w, []string{"ID", "Name"}, rows)
	return nil
}

func renderAppBundleDetail(w io.Writer, result *webcore.AppBundleDetail, render func(io.Writer, []string, [][]string)) error {
	render(
		w,
		[]string{"ID", "State", "Cleared For Sale", "Can Submit", "Can Remove From Review"},
		[][]string{{
			shared.OrNA(result.ID),
			shared.OrNA(result.State),
			strconv.FormatBool(result.ClearedForSale),
			strconv.FormatBool(result.CanSubmit),
			strconv.FormatBool(result.CanRemoveFromReview),
		}},
	)
	rows := make([][]string, 0, len(result.Apps))
	for i, app := range result.Apps {
		rows = append(rows, []string{
			strconv.Itoa(i + 1),
			shared.OrNA(app.ID),
			shared.OrNA(app.Name),
			shared.OrNA(app.Type),
			shared.OrNA(app.PriceTier),
		})
	}
	render(w, []string{"Position", "App ID", "Name", "Type", "Price Tier"}, rows)
	return nil
}
