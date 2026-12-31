package testflight

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newBetaNotificationsCommand returns the beta notifications command group.
func newBetaNotificationsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "beta-notifications",
		ShortUsage: "asc testflight beta-notifications <subcommand> [flags]",
		ShortHelp:  "Send TestFlight beta build notifications.",
		LongHelp: `Send TestFlight beta build notifications.

Examples:
  asc testflight beta-notifications create --build-id "BUILD_ID"`,
	},
		newBetaNotificationsCreateCommand(d),
	)
}

// newBetaNotificationsCreateCommand sends a beta notification for a build.
func newBetaNotificationsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID")
	shared.BindFlagAlias(fs, "build", "build-id")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc testflight beta-notifications create --build-id \"BUILD_ID\"",
		ShortHelp:  "Send a beta notification for a build.",
		LongHelp: `Send a beta notification for a build.

This also releases a build that beta app review approved to its external testers
when auto-notify is off: until then externalBuildState stays BETA_APPROVED and
they cannot install the build. When auto-notify is on, TestFlight does both by
itself, so the command sends nothing, says so on stderr, and prints
notificationAction auto_notify_enabled.

Examples:
  asc testflight beta-notifications create --build-id "BUILD_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedBuildID := strings.TrimSpace(*buildID)
			if trimmedBuildID == "" {
				return d.RequiredFlag("--build-id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("beta-notifications create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			detail, err := client.GetBuildBuildBetaDetail(requestCtx, trimmedBuildID)
			if err != nil {
				return fmt.Errorf("beta-notifications create: failed to inspect notification state: %w", err)
			}
			noteNothingSent := func() {
				fmt.Fprintf(d.IO.ErrOut, "Note: this command notified nobody. Auto-notify is on for build %s, so TestFlight notifies testers itself when the build becomes available to them.\n", shared.SanitizeTerminal(trimmedBuildID))
				shared.NoteExternalTestersWait(d.IO.ErrOut, trimmedBuildID, asc.BuildBetaDetailAttributes{AutoNotifyEnabled: true, ExternalBuildState: detail.Data.Attributes.ExternalBuildState})
			}
			if detail.Data.Attributes.AutoNotifyEnabled {
				noteNothingSent()
				return d.PrintOutput(&asc.BuildBetaNotificationResponse{
					NotificationAction: asc.BuildBetaGroupsNotificationActionAutoNotifyEnabled,
				}, *output.Output, *output.Pretty)
			}

			resp, err := client.CreateBuildBetaNotification(requestCtx, trimmedBuildID)
			if err != nil {
				return fmt.Errorf("beta-notifications create: failed to send: %w", err)
			}
			if resp.NotificationAction == asc.BuildBetaGroupsNotificationActionAutoNotifyEnabled {
				noteNothingSent()
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
