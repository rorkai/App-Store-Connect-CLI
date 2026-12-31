package web

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewWebCommand returns the web command group built on d.
func NewWebCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "web",
		ShortUsage: "asc web <subcommand> [flags]",
		ShortHelp:  "Apple web-session workflows: App Privacy, creating and deleting apps, agreements, App Review messages, and finance reports.",
		LongHelp: `WEB SESSION WORKFLOWS

Use Apple web sessions for App Store Connect and Developer Portal workflows.
Use ` + "`asc web apps create`" + ` as the canonical app-creation command in this family.

Examples:
  asc web auth status
  asc web agreements status
  asc web teams list
  asc web api-keys list --output json
  asc web api-keys view --key-id KEY_ID
  asc web api-keys create --name "Release automation"
  asc web sandbox create --first-name "Jane" --last-name "Tester" --email "jane+sandbox@example.com" --password "Passwordtest1" --territory "USA"
  asc web auth login --apple-id "user@example.com"
  asc web apps create --name "My App" --bundle-id "com.example.app" --sku "MYAPP123"
  asc web removed-apps list --paginate
  asc web privacy plan --app "123456789" --file "./privacy.json"
  asc web review list --app "123456789" --apple-id "user@example.com"
  asc web review show --app "123456789" --apple-id "user@example.com"
  asc web review subscriptions list --app "123456789" --apple-id "user@example.com"
  asc web subscriptions availability remove-from-sale --subscription-id "SUB_ID" --confirm
  asc web analytics overview --app "123456789" --start 2025-12-24 --end 2026-03-23`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newWebAuthCommand(d),
			newWebAgreementsCommand(d),
			newWebBusinessCommand(d),
			newWebFinanceCommand(d),
			newWebIAPCommand(d),
			newWebAPIKeysCommand(d),
			newWebSandboxCommand(d),
			newWebAppsCommand(d),
			newWebRemovedAppsCommand(d),
			newWebAppBundlesCommand(d),
			newWebTeamsCommand(d),
			newWebBundleIDsCommand(d),
			newWebServiceIDsCommand(d),
			newWebSignInKeysCommand(d),
			newWebPushKeysCommand(d),
			newWebCapabilityRequestsCommand(d),
			newWebWebsitePushIDsCommand(d),
			newWebICloudContainersCommand(d),
			newWebAppGroupsCommand(d),
			newWebPrivacyCommand(d),
			newWebReviewCommand(d),
			newWebSubscriptionsCommand(d),
			newWebAnalyticsCommand(d),
			newWebXcodeCloudCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return flag.ErrHelp
			}
			fmt.Fprintf(d.IO.ErrOut, "Unknown subcommand: %s\n\n", strings.TrimSpace(args[0]))
			return flag.ErrHelp
		},
	}
}
