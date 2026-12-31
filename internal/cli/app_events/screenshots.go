package app_events

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAppEventScreenshotsCommand returns the app event screenshots command group.
func newAppEventScreenshotsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "screenshots",
		ShortUsage: "asc app-events screenshots <subcommand> [flags]",
		ShortHelp:  "Manage in-app event screenshots.",
		LongHelp: `Manage in-app event screenshots.

Examples:
  asc app-events screenshots list --event-id "EVENT_ID"
  asc app-events screenshots create --localization-id "LOC_ID" --path "./event.png" --asset-type EVENT_CARD`,
	},
		newAppEventScreenshotsListCommand(d),
		newAppEventScreenshotsRelationshipsCommand(d),
		newAppEventScreenshotsGetCommand(d),
		newAppEventScreenshotsCreateCommand(d),
		newAppEventScreenshotsDeleteCommand(d),
	)
}

// newAppEventScreenshotsRelationshipsCommand returns the app event screenshots links subcommand.
func newAppEventScreenshotsRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("screenshots links", flag.ExitOnError)

	eventID := shared.BindResourceIDFlag(fs, "event-id", "appEvents", "App event ID")
	localizationID := shared.BindResourceIDFlag(fs, "localization-id", "appEventLocalizations", "App event localization ID")
	locale := fs.String("locale", "", "Locale (e.g., en-US) when resolving localization")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "links",
		ShortUsage: "asc app-events screenshots links [flags]",
		ShortHelp:  "List screenshot relationships for an in-app event localization.",
		LongHelp: `List screenshot relationships for an in-app event localization.

Examples:
  asc app-events screenshots links --localization-id "LOC_ID"
  asc app-events screenshots links --event-id "EVENT_ID" --locale "en-US"
  asc app-events screenshots links --event-id "EVENT_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "app-events screenshots links", 200); err != nil {
				return err
			}

			trimmedNext := strings.TrimSpace(*next)
			if trimmedNext == "" && strings.TrimSpace(*localizationID) == "" && strings.TrimSpace(*eventID) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --event-id or --localization-id is required")
				return shared.MissingRequiredUsageError("")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-events screenshots links: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resolvedLocalizationID := strings.TrimSpace(*localizationID)
			if trimmedNext == "" {
				resolvedLocalizationID, err = resolveAppEventLocalizationID(requestCtx, d, client, *eventID, resolvedLocalizationID, *locale)
				if err != nil {
					return fmt.Errorf("app-events screenshots links: %w", err)
				}
			}

			opts := []asc.LinkagesOption{
				asc.Limit[asc.LinkagesOption](*limit),
				asc.NextURL[asc.LinkagesOption](*next),
			}

			if *paginate {
				paginateOpts := append([]asc.LinkagesOption{asc.Limit[asc.LinkagesOption](200)}, opts...)
				firstPage, err := client.GetAppEventScreenshotsRelationships(requestCtx, resolvedLocalizationID, paginateOpts...)
				if err != nil {
					return fmt.Errorf("app-events screenshots links: failed to fetch: %w", err)
				}
				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppEventScreenshotsRelationships(ctx, resolvedLocalizationID, asc.NextURL[asc.LinkagesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("app-events screenshots links: %w", err)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppEventScreenshotsRelationships(requestCtx, resolvedLocalizationID, opts...)
			if err != nil {
				return fmt.Errorf("app-events screenshots links: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppEventScreenshotsListCommand returns the app event screenshots list subcommand.
func newAppEventScreenshotsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("screenshots list", flag.ExitOnError)

	eventID := shared.BindResourceIDFlag(fs, "event-id", "appEvents", "App event ID")
	localizationID := shared.BindResourceIDFlag(fs, "localization-id", "appEventLocalizations", "App event localization ID")
	locale := fs.String("locale", "", "Locale (e.g., en-US) when resolving localization")
	shared.RefuseBlankFlags(fs, "locale")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc app-events screenshots list [flags]",
		ShortHelp:  "List screenshots for an in-app event localization.",
		LongHelp: `List screenshots for an in-app event localization.

Examples:
  asc app-events screenshots list --localization-id "LOC_ID"
  asc app-events screenshots list --event-id "EVENT_ID" --locale "en-US"
  asc app-events screenshots list --event-id "EVENT_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "app-events screenshots list", 200); err != nil {
				return err
			}
			if strings.TrimSpace(*next) == "" && strings.TrimSpace(*localizationID) == "" && strings.TrimSpace(*eventID) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --event-id or --localization-id is required")
				return shared.MissingRequiredUsageError("")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-events screenshots list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resolvedLocalizationID := strings.TrimSpace(*localizationID)
			if strings.TrimSpace(*next) == "" {
				resolvedLocalizationID, err = resolveAppEventLocalizationID(requestCtx, d, client, *eventID, resolvedLocalizationID, *locale)
				if err != nil {
					return fmt.Errorf("app-events screenshots list: %w", err)
				}
			}

			opts := []asc.AppEventScreenshotsOption{
				asc.Limit[asc.AppEventScreenshotsOption](*limit),
				asc.NextURL[asc.AppEventScreenshotsOption](*next),
			}

			if *paginate {
				paginateOpts := append([]asc.AppEventScreenshotsOption{asc.Limit[asc.AppEventScreenshotsOption](200)}, opts...)
				firstPage, err := client.GetAppEventScreenshots(requestCtx, resolvedLocalizationID, paginateOpts...)
				if err != nil {
					return fmt.Errorf("app-events screenshots list: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppEventScreenshots(ctx, resolvedLocalizationID, asc.NextURL[asc.AppEventScreenshotsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("app-events screenshots list: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppEventScreenshots(requestCtx, resolvedLocalizationID, opts...)
			if err != nil {
				return fmt.Errorf("app-events screenshots list: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppEventScreenshotsGetCommand returns the app event screenshots get subcommand.
func newAppEventScreenshotsGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "screenshots view",
		Name:        "view",
		ShortUsage:  "asc app-events screenshots view --screenshot-id \"SHOT_ID\"",
		ShortHelp:   "View an in-app event screenshot by ID.",
		LongHelp: `View an in-app event screenshot by ID.

Examples:
  asc app-events screenshots view --screenshot-id "SHOT_ID"`,
		IDFlag:  "screenshot-id",
		IDUsage: "App event screenshot ID",
		IDType:  "appEventScreenshots",
		Flags: func(fs *flag.FlagSet) func() error {
			shared.BindFlagAlias(fs, "id", "screenshot-id")
			return nil
		},
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppEventScreenshot(ctx, id)
		},
	})
}

// newAppEventScreenshotsCreateCommand returns the app event screenshots create subcommand.
func newAppEventScreenshotsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("screenshots create", flag.ExitOnError)

	eventID := shared.BindResourceIDFlag(fs, "event-id", "appEvents", "App event ID")
	localizationID := shared.BindResourceIDFlag(fs, "localization-id", "appEventLocalizations", "App event localization ID")
	locale := fs.String("locale", "", "Locale (e.g., en-US) when resolving localization")
	path := fs.String("path", "", "Path to screenshot file")
	assetType := fs.String("asset-type", "", "Asset type: "+strings.Join(asc.ValidAppEventAssetTypes, ", "))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc app-events screenshots create [flags]",
		ShortHelp:  "Upload a screenshot for an in-app event localization.",
		LongHelp: `Upload a screenshot for an in-app event localization.

Examples:
  asc app-events screenshots create --localization-id "LOC_ID" --path "./event.png" --asset-type EVENT_CARD
  asc app-events screenshots create --event-id "EVENT_ID" --locale "en-US" --path "./event.png" --asset-type EVENT_DETAILS_PAGE`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			pathValue := strings.TrimSpace(*path)
			if pathValue == "" {
				return d.RequiredFlag("--path")
			}
			if strings.TrimSpace(*localizationID) == "" && strings.TrimSpace(*eventID) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --event-id or --localization-id is required")
				return shared.MissingRequiredUsageError("")
			}

			normalizedAssetType, err := normalizeAppEventAssetType(*assetType)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.HelpErrorFor(err)
			}

			file, info, err := openAssetFile(pathValue)
			if err != nil {
				return fmt.Errorf("app-events screenshots create: %w", err)
			}
			defer file.Close()

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-events screenshots create: %w", err)
			}

			requestCtx, cancel := d.ResolvedTimeout(ctx, appEventAssetUploadDefaultTimeout)
			defer cancel()

			resolvedLocalizationID, err := resolveAppEventLocalizationID(requestCtx, d, client, *eventID, *localizationID, *locale)
			if err != nil {
				return fmt.Errorf("app-events screenshots create: %w", err)
			}

			resp, err := client.CreateAppEventScreenshot(requestCtx, resolvedLocalizationID, info.Name(), info.Size(), normalizedAssetType)
			if err != nil {
				return fmt.Errorf("app-events screenshots create: failed to create: %w", err)
			}
			if resp == nil || len(resp.Data.Attributes.UploadOperations) == 0 {
				return fmt.Errorf("app-events screenshots create: no upload operations returned")
			}

			if err := asc.UploadAssetFromFile(requestCtx, file, info.Size(), resp.Data.Attributes.UploadOperations); err != nil {
				return fmt.Errorf("app-events screenshots create: upload failed: %w", discardAppEventReservation(requestCtx, d, resp.Data.ID, appEventScreenshotDeleteCommand, client.DeleteAppEventScreenshot, err))
			}

			_, err = client.UpdateAppEventScreenshot(requestCtx, resp.Data.ID, true)
			if err != nil {
				return fmt.Errorf("app-events screenshots create: failed to commit upload: %w", appEventCommitError(requestCtx, d, resp.Data.ID, appEventScreenshotDeleteCommand, client.DeleteAppEventScreenshot, err))
			}

			finalResp, err := waitForAppEventScreenshotDelivery(requestCtx, d, client, resp.Data.ID)
			if err != nil {
				return fmt.Errorf("app-events screenshots create: %w", err)
			}
			if finalResp != nil {
				return d.PrintOutput(finalResp, *output.Output, *output.Pretty)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppEventScreenshotsDeleteCommand returns the app event screenshots delete subcommand.
func newAppEventScreenshotsDeleteCommand(d *shared.Deps) *ffcli.Command {
	command := shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "screenshots delete",
		Name:        "delete",
		ShortUsage:  "asc app-events screenshots delete --screenshot-id \"SHOT_ID\" --confirm",
		ShortHelp:   "Delete an in-app event screenshot.",
		LongHelp: `Delete an in-app event screenshot.

Examples:
  asc app-events screenshots delete --screenshot-id "SHOT_ID" --confirm`,
		IDFlag:  "screenshot-id",
		IDUsage: "App event screenshot ID",
		IDType:  "appEventScreenshots",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteAppEventScreenshot(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
	shared.BindFlagAlias(command.FlagSet, "id", "screenshot-id")
	return command
}
