package iap

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newIAPContentCommand returns the content command group.
func newIAPContentCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "content",
		ShortUsage: "asc iap content <subcommand> [flags]",
		ShortHelp:  "Fetch in-app purchase content metadata.",
		LongHelp: `Fetch in-app purchase content metadata.

Examples:
  asc iap content view --iap-id "IAP_ID"`,
	},
		newIAPContentGetCommand(d),
	)
}

// newIAPContentGetCommand returns the content get subcommand.
func newIAPContentGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("content view", flag.ExitOnError)

	appID := addIAPLookupAppFlag(fs)
	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")
	contentID := shared.BindResourceIDFlag(fs, "content-id", "inAppPurchaseContents", "In-app purchase content ID")
	iapFields := fs.String("iap-fields", "", "fields[inAppPurchases] for the included in-app purchase (comma-separated)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc iap content view --iap-id \"IAP_ID\"",
		ShortHelp:  "View in-app purchase content metadata.",
		LongHelp: `View in-app purchase content metadata.

Examples:
  asc iap content view --iap-id "IAP_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			iapValue := strings.TrimSpace(*iapID)
			contentValue := strings.TrimSpace(*contentID)
			if iapValue == "" && contentValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --iap-id or --content-id is required")
				return shared.MissingRequiredUsageError("")
			}
			if iapValue != "" && contentValue != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --iap-id and --content-id are mutually exclusive")
				return flag.ErrHelp
			}
			fieldValues, err := shared.NormalizeSelection(*iapFields, iapVersionIAPFields, "--iap-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap content view: %w", err))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap content view: %w", err)
			}

			if contentValue != "" {
				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				resp, err := client.GetInAppPurchaseContentByID(requestCtx, contentValue, asc.WithIAPContentIAPFields(fieldValues))
				if err != nil {
					return shared.WithNotFoundRecovery(fmt.Errorf("iap content view: failed to fetch: %w", err), "--content-id", "Find the content ID with asc iap content view --iap-id IAP_ID --output json and use its data.id.")
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			iapValue, err = resolveIAPLookupIDWithTimeout(ctx, d, client, *appID, iapValue)
			if err != nil {
				return err
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetInAppPurchaseContent(requestCtx, iapValue, asc.WithIAPContentIAPFields(fieldValues))
			if err != nil {
				return shared.WithNotFoundRecovery(fmt.Errorf("iap content view: failed to fetch: %w", err), "--iap-id", iapIDNotFoundHint)
			}
			if strings.TrimSpace(resp.Data.ID) == "" {
				fmt.Fprintf(d.IO.ErrOut, "In-app purchase %s has no content hosted by Apple.\n", asc.SanitizeTerminalText(iapValue))
				return shared.NewNotConfiguredReportedError(
					fmt.Errorf("iap content view: in-app purchase %q has no hosted content", iapValue),
					"This in-app purchase has no content hosted by Apple, so there is nothing to view.",
				)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
