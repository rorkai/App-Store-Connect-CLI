package web

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

var listRemovedWebAppsFn = func(ctx context.Context, client *webcore.Client, opts webcore.RemovedAppsListOptions) (*webcore.RemovedAppsListResponse, error) {
	return client.ListRemovedApps(ctx, opts)
}

var restoreRemovedWebAppFn = func(ctx context.Context, client *webcore.Client, appID string) error {
	_, err := client.RestoreApp(ctx, appID)
	return err
}

var setRemovedWebAppPermissionFn = func(ctx context.Context, client *webcore.Client, appID, access string) error {
	return client.SetUserAppPermission(ctx, appID, access)
}

// newWebRemovedAppsCommand returns the removed apps command group.
func newWebRemovedAppsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "web removed-apps",
		Name:        "removed-apps",
		ShortUsage:  "asc web removed-apps <subcommand> [flags]",
		ShortHelp:   "Inspect removed apps via web sessions.",
		LongHelp: `WEB SESSION WORKFLOWS

Inspect apps shown in App Store Connect's Removed Apps status view.

Examples:
  asc web removed-apps list
  asc web removed-apps list --paginate --output table
  asc web removed-apps list --apple-id "user@example.com" --output json`,
	},
		newWebRemovedAppsListCommand(d),
		newWebRemovedAppsRestoreCommand(d),
	)
}

// newWebRemovedAppsListCommand lists removed apps using the internal web API.
func newWebRemovedAppsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web removed-apps list", flag.ExitOnError)

	authFlags := bindWebSessionFlagsWithSessionFromEnv(fs)
	limit := fs.Int("limit", webcore.DefaultRemovedAppsLimit, shared.LimitFlagUsage(webcore.MaxRemovedAppsLimit))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc web removed-apps list [flags]",
		ShortHelp:  "List removed apps via Apple web sessions.",
		LongHelp: `List apps from App Store Connect's Removed Apps status view using the
Apple web-session API.

By default, this command uses the cached web session. Pass --session-from-env
to use ASC_WEB_SESSION in memory without persistence. This mode does not read
or write the session cache or keychain.

Examples:
  asc web removed-apps list
  asc web removed-apps list --session-from-env --output json
  asc web removed-apps list --limit 25 --output table
  asc web removed-apps list --paginate --output json
  asc web removed-apps list --next "<links.next>"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if *limit < 1 || *limit > webcore.MaxRemovedAppsLimit {
				return d.InvalidUsageError(fmt.Sprintf("web removed-apps list: --limit must be between 1 and %d", webcore.MaxRemovedAppsLimit))
			}
			nextValue := strings.TrimSpace(*next)
			if nextValue != "" && *paginate {
				return d.InvalidUsageError("web removed-apps list: --next cannot be combined with --paginate")
			}
			if err := validateRemovedAppsNextURL(nextValue); err != nil {
				return d.UsageErr(fmt.Errorf("web removed-apps list: %w", err))
			}
			if err := d.RejectNextFlagConflicts(fs, nextValue, "web removed-apps list", "limit"); err != nil {
				return err
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, "web removed-apps list")
			}

			result, err := listRemovedWebAppsFn(requestCtx, newWebClientFn(session), webcore.RemovedAppsListOptions{
				Limit:    *limit,
				Next:     nextValue,
				Paginate: *paginate,
			})
			if err != nil {
				return withWebAuthHint(err, "web removed-apps list")
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderRemovedAppsTable(d, result) },
				func() error { return renderRemovedAppsMarkdown(d, result) },
			)
		},
	}
}

// newWebRemovedAppsRestoreCommand restores a removed app and configures access.
func newWebRemovedAppsRestoreCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web removed-apps restore", flag.ExitOnError)
	app := fs.String("app", "", "App Store Connect app ID")
	access := fs.String("access", "", "Access mode: limited or full")
	confirm := fs.Bool("confirm", false, "Confirm restoring this app (required)")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "restore", ShortUsage: "asc web removed-apps restore --app APP_ID --access limited|full --confirm [flags]", ShortHelp: "Restore a removed app via Apple web API.", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id, mode := strings.TrimSpace(*app), strings.ToLower(strings.TrimSpace(*access))
			if id == "" {
				return shared.WithJSONRecoveryHint(d.RequiredFlagError("--app", "--app is required"), "Find the removed app's ID with `asc web removed-apps list` and pass it with --app.")
			}
			if mode != "limited" && mode != "full" {
				return d.InvalidUsageError("--access must be limited or full")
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
				return withWebAuthHint(err, "web removed-apps restore")
			}
			client := newWebClientFn(session)
			if err = restoreRemovedWebAppFn(requestCtx, client, id); err != nil {
				return withUnconfirmedRestoreHint(fmt.Errorf("web removed-apps restore failed: app PATCH: %w", err), id, mode)
			}
			verified, err := waitForWebAppRemovalState(requestCtx, client, id, false)
			if err != nil {
				return fmt.Errorf("web removed-apps restore failed: could not verify removed state: %w", err)
			}
			if verified == nil || !verified.RemovedKnown || verified.Removed {
				err := shared.WithRecoveryTemplate(fmt.Errorf("web removed-apps restore failed: Apple did not confirm app %q is restored", id),
					`Check whether asc web removed-apps list --paginate still shows the app. Access was not changed; rerunning asc web removed-apps restore --app "APP_ID" --access ACCESS --confirm is safe and sets it once Apple shows the app restored.`, "APP_ID", id, "ACCESS", mode)
				if verified == nil || !verified.RemovedKnown {
					return webAppDeleteUnconfirmable(err)
				}
				return webAppDeleteRefusal(err, shared.DiagnosticStateNotReady)
			}
			if err = setRemovedWebAppPermissionFn(requestCtx, client, id, mode); err != nil {
				err = fmt.Errorf("web removed-apps restore failed: app was restored but access update failed: %w", err)
				return withUnconfirmedRestoreHint(err, id, mode)
			}
			return d.PrintOutput(&asc.WebRemovedAppRestoreResult{AppID: id, Access: mode, Removed: false, PermissionWritten: true}, *output.Output, *output.Pretty)
		},
	}
}

// withUnconfirmedRestoreHint names the rerun that finishes a restore when Apple
// did not answer one of its two changes.
func withUnconfirmedRestoreHint(err error, appID, access string) error {
	if !webChangeOutcomeUnknown(err) {
		return withWebAuthHint(err, "web removed-apps restore")
	}
	return shared.WithRecoveryTemplate(&shared.MutationOutcomeUnknownError{Err: err},
		`The change is unconfirmed: Apple may have applied it. asc web removed-apps list --paginate shows whether the app is still removed. Rerunning asc web removed-apps restore --app "APP_ID" --access ACCESS --confirm is safe and also sets the access.`, "APP_ID", appID, "ACCESS", access)
}

func validateRemovedAppsNextURL(next string) error {
	next = strings.TrimSpace(next)
	if next == "" {
		return nil
	}
	parsed, err := url.Parse(next)
	if err != nil {
		return fmt.Errorf("--next must be a valid URL: %w", err)
	}
	if parsed.IsAbs() {
		if parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, "appstoreconnect.apple.com") {
			return fmt.Errorf("--next must be an App Store Connect web URL")
		}
	} else if parsed.Host != "" {
		return fmt.Errorf("--next must be an App Store Connect web URL")
	}
	if path := parsed.EscapedPath(); path != "/iris/v1/apps" && path != "/apps" {
		return fmt.Errorf("--next must be an App Store Connect web URL")
	}
	if parsed.Query().Get("filter[removed]") != "true" {
		return fmt.Errorf("--next must include filter[removed]=true")
	}
	return nil
}

func removedAppsHeaders() []string {
	return []string{"ID", "Name", "Bundle ID", "Version", "Status", "SKU"}
}

func removedAppsRows(result *webcore.RemovedAppsListResponse) [][]string {
	if result == nil {
		return nil
	}
	rows := make([][]string, 0, len(result.Data))
	for _, app := range result.Data {
		rows = append(rows, []string{
			shared.OrNA(app.ID),
			shared.OrNA(app.Name),
			shared.OrNA(app.BundleID),
			shared.OrNA(app.VersionSummary),
			shared.OrNA(app.Status),
			shared.OrNA(app.SKU),
		})
	}
	return rows
}

func renderRemovedAppsTable(d *shared.Deps, result *webcore.RemovedAppsListResponse) error {
	asc.RenderTableTo(d.IO.Out, removedAppsHeaders(), removedAppsRows(result))
	return nil
}

func renderRemovedAppsMarkdown(d *shared.Deps, result *webcore.RemovedAppsListResponse) error {
	asc.RenderMarkdownTo(d.IO.Out, removedAppsHeaders(), removedAppsRows(result))
	return nil
}
