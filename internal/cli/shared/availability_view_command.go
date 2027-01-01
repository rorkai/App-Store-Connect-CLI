package shared

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// NewAvailabilityViewCommand builds the app availability view command under
// group, the command path without "asc " (`pricing availability`).
func NewAvailabilityViewCommand(d *Deps, group string) *ffcli.Command {
	name := group + " view"
	fs := d.NewFlagSet(name, flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	id := BindResourceIDFlag(fs, "id", "appAvailabilities", "App availability ID")
	allowMissing := fs.Bool("allow-missing", false, "Return configured=false (exit 0) when the app has no availability yet; needs --app")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: fmt.Sprintf("asc %s --app \"APP_ID\" | asc %s --id \"AVAILABILITY_ID\"", name, name),
		ShortHelp:  "View app availability.",
		LongHelp: fmt.Sprintf(`View app availability.

Examples:
  asc %s --app "123456789"
  asc %s --app "123456789" --allow-missing
  asc %s --id "AVAILABILITY_ID"`, name, name, name),
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			idValue := strings.TrimSpace(*id)
			appValue := ""
			if idValue == "" {
				appValue = d.ResolveAppID(*appID)
			}
			if idValue == "" && appValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app or --id is required (or set ASC_APP_ID)")
				return MissingRequiredUsageError("")
			}
			if idValue != "" && strings.TrimSpace(*appID) != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --id and --app are mutually exclusive")
				return flag.ErrHelp
			}
			if idValue != "" && *allowMissing {
				return d.UsageError("--allow-missing needs --app; an availability ID that does not exist is always an error")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			var resp *asc.AppAvailabilityV2Response
			if idValue != "" {
				resp, err = client.GetAppAvailabilityV2ByID(requestCtx, idValue)
			} else {
				resp, err = client.GetAppAvailabilityV2(requestCtx, appValue)
			}
			if err != nil {
				if idValue == "" && asc.IsMissingResourceOfType(err, "appAvailabilities") {
					if *allowMissing {
						return d.PrintOutput(&asc.AvailabilityNotConfiguredResult{AppID: appValue}, *output.Output, *output.Pretty)
					}
					safeAppID := asc.SanitizeTerminalText(appValue)
					fmt.Fprintf(d.IO.ErrOut, "App %s has no availability configured yet; create it with: asc pricing availability create --app %s --territory \"TERRITORIES\" --available true --available-in-new-territories TRUE_OR_FALSE\n", safeAppID, safeAppID)
					return NewNotConfiguredReportedError(
						fmt.Errorf("%s: app %q has no availability configured", name, appValue),
						"This app has no availability yet. Create it with asc pricing availability create --app APP_ID --territory TERRITORIES --available true --available-in-new-territories TRUE_OR_FALSE.",
					)
				}
				if idValue == "" && IsAppAvailabilityMissing(err) {
					return NewErrorWithCause(
						fmt.Errorf("%s: app availability not found for app %q: %w", name, appValue, asc.ErrNotFound),
						err,
					)
				}
				return fmt.Errorf("%s: %w", name, err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
