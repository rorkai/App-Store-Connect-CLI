package storekit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

func retentionMessagingCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "storekit retention-messaging",
		Name:        "retention-messaging",
		ShortUsage:  "asc storekit retention-messaging <subcommand> [flags]",
		ShortHelp:   "Manage subscription Retention Messaging resources.",
		LongHelp: `Manage Apple's subscription Retention Messaging resources.

Access requires Apple approval and a dedicated In-App Purchase API key.

Examples:
  asc storekit retention-messaging images list --environment sandbox
  asc storekit retention-messaging messages upload --message-id UUID --file message.json --environment sandbox
  asc storekit retention-messaging defaults set --product-id com.example.monthly --locale en-US --message-id UUID --environment production
  asc storekit retention-messaging endpoint set --url https://example.com/retention --environment production`,
	},
		imagesCommand(d),
		messagesCommand(d),
		defaultsCommand(d),
		endpointCommand(d),
		performanceCommand(d),
	)
}

func imagesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "storekit retention-messaging images",
		Name:        "images",
		ShortUsage:  "asc storekit retention-messaging images <subcommand> [flags]",
		ShortHelp:   "Upload, list, and delete retention images.",
	},
		imagesListCommand(d), imagesUploadCommand(d), imagesDeleteCommand(d),
	)
}

func imagesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging images list", flag.ExitOnError)
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "list", "asc storekit retention-messaging images list --environment ENV [flags]", "List retention images.", fs, func(ctx context.Context, args []string) error {
		client, _, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging images list", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		result, err := client.ListImages(requestCtx)
		if err != nil {
			return fmt.Errorf("storekit retention-messaging images list: %w", err)
		}
		rows := make([][]string, 0, len(result.ImageIdentifiers))
		for _, image := range result.ImageIdentifiers {
			rows = append(rows, []string{image.ImageIdentifier, string(image.ImageSize), image.ImageState})
		}
		return printOutput(d, result, *output.Output, *output.Pretty, []string{"Image ID", "Size", "State"}, rows)
	})
}

func imagesUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging images upload", flag.ExitOnError)
	imageID := fs.String("image-id", "", "Client-generated image UUID")
	file := fs.String("file", "", "Path to a PNG image")
	size := fs.String("image-size", string(storekitapi.ImageSizeFull), "Image size: FULL_SIZE, UNIVERSAL_ASSET, or BULLET_POINT")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "upload", "asc storekit retention-messaging images upload --image-id UUID --file IMAGE.png --environment ENV [flags]", "Upload a PNG retention image.", fs, func(ctx context.Context, args []string) error {
		if err := requireFlag(d, "--image-id", *imageID); err != nil {
			return err
		}
		if err := validateUUIDFlag(d, "--image-id", *imageID); err != nil {
			return err
		}
		if err := requireFlag(d, "--file", *file); err != nil {
			return err
		}
		imageSize := storekitapi.ImageSize(strings.ToUpper(strings.TrimSpace(*size)))
		if imageSize != storekitapi.ImageSizeFull && imageSize != storekitapi.ImageSizeUniversalAsset && imageSize != storekitapi.ImageSizeBulletPoint {
			return d.InvalidUsageError("--image-size must be one of: FULL_SIZE, UNIVERSAL_ASSET, BULLET_POINT")
		}
		data, err := readPNG(*file, imageSize)
		if err != nil {
			return d.UsageErr(err)
		}
		client, environment, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging images upload", err)
		}
		requestCtx, cancel := d.UploadTimeout(ctx)
		defer cancel()
		if err := client.UploadImage(requestCtx, *imageID, imageSize, data); err != nil {
			return fmt.Errorf("storekit retention-messaging images upload: %w", err)
		}
		result := mutation("image", *imageID, "uploaded", environment)
		return printMutation(d, result, *output.Output, *output.Pretty)
	})
}

func imagesDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging images delete", flag.ExitOnError)
	imageID := fs.String("image-id", "", "Image UUID")
	confirm := fs.Bool("confirm", false, "Confirm image deletion")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "delete", "asc storekit retention-messaging images delete --image-id UUID --environment ENV --confirm [flags]", "Delete a retention image.", fs, func(ctx context.Context, args []string) error {
		if err := requireFlag(d, "--image-id", *imageID); err != nil {
			return err
		}
		if err := d.RequireConfirm(*confirm); err != nil {
			return err
		}
		if err := validateUUIDFlag(d, "--image-id", *imageID); err != nil {
			return err
		}
		client, environment, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging images delete", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		if err := client.DeleteImage(requestCtx, *imageID); err != nil {
			return fmt.Errorf("storekit retention-messaging images delete: %w", err)
		}
		return printMutation(d, mutation("image", *imageID, "deleted", environment), *output.Output, *output.Pretty)
	})
}

func messagesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "storekit retention-messaging messages",
		Name:        "messages",
		ShortUsage:  "asc storekit retention-messaging messages <subcommand> [flags]",
		ShortHelp:   "Upload, list, and delete retention messages.",
	},
		messagesListCommand(d), messagesUploadCommand(d), messagesDeleteCommand(d),
	)
}

func messagesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging messages list", flag.ExitOnError)
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "list", "asc storekit retention-messaging messages list --environment ENV [flags]", "List retention messages.", fs, func(ctx context.Context, args []string) error {
		client, _, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging messages list", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		result, err := client.ListMessages(requestCtx)
		if err != nil {
			return fmt.Errorf("storekit retention-messaging messages list: %w", err)
		}
		rows := make([][]string, 0, len(result.MessageIdentifiers))
		for _, message := range result.MessageIdentifiers {
			rows = append(rows, []string{message.MessageIdentifier, message.MessageState})
		}
		return printOutput(d, result, *output.Output, *output.Pretty, []string{"Message ID", "State"}, rows)
	})
}

func messagesUploadCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging messages upload", flag.ExitOnError)
	messageID := fs.String("message-id", "", "Client-generated message UUID")
	file := fs.String("file", "", "Path to a retention message JSON file")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "upload", "asc storekit retention-messaging messages upload --message-id UUID --file MESSAGE.json --environment ENV [flags]", "Upload a retention message.", fs, func(ctx context.Context, args []string) error {
		if err := requireFlag(d, "--message-id", *messageID); err != nil {
			return err
		}
		if err := validateUUIDFlag(d, "--message-id", *messageID); err != nil {
			return err
		}
		if err := requireFlag(d, "--file", *file); err != nil {
			return err
		}
		message, err := readMessage(*file)
		if err != nil {
			return d.UsageErr(err)
		}
		client, environment, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging messages upload", err)
		}
		requestCtx, cancel := d.UploadTimeout(ctx)
		defer cancel()
		if err := client.UploadMessage(requestCtx, *messageID, message); err != nil {
			return fmt.Errorf("storekit retention-messaging messages upload: %w", err)
		}
		return printMutation(d, mutation("message", *messageID, "uploaded", environment), *output.Output, *output.Pretty)
	})
}

func messagesDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging messages delete", flag.ExitOnError)
	messageID := fs.String("message-id", "", "Message UUID")
	confirm := fs.Bool("confirm", false, "Confirm message deletion")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "delete", "asc storekit retention-messaging messages delete --message-id UUID --environment ENV --confirm [flags]", "Delete a retention message.", fs, func(ctx context.Context, args []string) error {
		if err := requireFlag(d, "--message-id", *messageID); err != nil {
			return err
		}
		if err := d.RequireConfirm(*confirm); err != nil {
			return err
		}
		if err := validateUUIDFlag(d, "--message-id", *messageID); err != nil {
			return err
		}
		client, environment, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging messages delete", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		if err := client.DeleteMessage(requestCtx, *messageID); err != nil {
			return fmt.Errorf("storekit retention-messaging messages delete: %w", err)
		}
		return printMutation(d, mutation("message", *messageID, "deleted", environment), *output.Output, *output.Pretty)
	})
}

func defaultsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "storekit retention-messaging defaults",
		Name:        "defaults",
		ShortUsage:  "asc storekit retention-messaging defaults <subcommand> [flags]",
		ShortHelp:   "View, set, and delete product-locale default messages.",
	},
		defaultViewCommand(d), defaultSetCommand(d), defaultDeleteCommand(d),
	)
}

func bindDefaultFlags(fs *flag.FlagSet) (*string, *string) {
	return fs.String("product-id", "", "Subscription product ID"), fs.String("locale", "", "App Store locale, for example en-US")
}

func defaultViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging defaults view", flag.ExitOnError)
	productID, locale := bindDefaultFlags(fs)
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "view", "asc storekit retention-messaging defaults view --product-id ID --locale LOCALE --environment ENV [flags]", "View the default retention message.", fs, func(ctx context.Context, args []string) error {
		if err := validateDefaultInvocation(d, *productID, *locale); err != nil {
			return err
		}
		client, _, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging defaults view", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		result, err := client.GetDefault(requestCtx, *productID, *locale)
		if err != nil {
			return fmt.Errorf("storekit retention-messaging defaults view: %w", err)
		}
		return printOutput(d, result, *output.Output, *output.Pretty, []string{"Message ID"}, [][]string{{result.MessageIdentifier}})
	})
}

func defaultSetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging defaults set", flag.ExitOnError)
	productID, locale := bindDefaultFlags(fs)
	messageID := fs.String("message-id", "", "Approved retention message UUID")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "set", "asc storekit retention-messaging defaults set --product-id ID --locale LOCALE --message-id UUID --environment ENV [flags]", "Set the default retention message.", fs, func(ctx context.Context, args []string) error {
		if err := validateDefaultInvocation(d, *productID, *locale); err != nil {
			return err
		}
		if err := requireFlag(d, "--message-id", *messageID); err != nil {
			return err
		}
		if err := validateUUIDFlag(d, "--message-id", *messageID); err != nil {
			return err
		}
		client, _, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging defaults set", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		result, err := client.SetDefault(requestCtx, *productID, *locale, *messageID)
		if err != nil {
			return fmt.Errorf("storekit retention-messaging defaults set: %w", err)
		}
		return printOutput(d, result, *output.Output, *output.Pretty, []string{"Message ID"}, [][]string{{result.MessageIdentifier}})
	})
}

func defaultDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging defaults delete", flag.ExitOnError)
	productID, locale := bindDefaultFlags(fs)
	confirm := fs.Bool("confirm", false, "Confirm default deletion")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "delete", "asc storekit retention-messaging defaults delete --product-id ID --locale LOCALE --environment ENV --confirm [flags]", "Delete the default retention message.", fs, func(ctx context.Context, args []string) error {
		if err := validateDefaultInvocation(d, *productID, *locale); err != nil {
			return err
		}
		if err := d.RequireConfirm(*confirm); err != nil {
			return err
		}
		client, environment, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging defaults delete", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		if err := client.DeleteDefault(requestCtx, *productID, *locale); err != nil {
			return fmt.Errorf("storekit retention-messaging defaults delete: %w", err)
		}
		identifier := strings.TrimSpace(*productID) + "/" + strings.TrimSpace(*locale)
		return printMutation(d, mutation("default", identifier, "deleted", environment), *output.Output, *output.Pretty)
	})
}

func endpointCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "storekit retention-messaging endpoint",
		Name:        "endpoint",
		ShortUsage:  "asc storekit retention-messaging endpoint <subcommand> [flags]",
		ShortHelp:   "View, set, and delete the realtime endpoint URL.",
	},
		endpointViewCommand(d), endpointSetCommand(d), endpointDeleteCommand(d),
	)
}

func endpointViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging endpoint view", flag.ExitOnError)
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "view", "asc storekit retention-messaging endpoint view --environment ENV [flags]", "View the realtime retention endpoint URL.", fs, func(ctx context.Context, args []string) error {
		client, _, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging endpoint view", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		result, err := client.GetRealtimeURL(requestCtx)
		if err != nil {
			return fmt.Errorf("storekit retention-messaging endpoint view: %w", err)
		}
		return printOutput(d, result, *output.Output, *output.Pretty, []string{"Endpoint URL"}, [][]string{{result.RealtimeURL}})
	})
}

func endpointSetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging endpoint set", flag.ExitOnError)
	realtimeURL := fs.String("url", "", "Complete HTTPS Get Retention Message endpoint URL")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "set", "asc storekit retention-messaging endpoint set --url HTTPS_URL --environment ENV [flags]", "Set the realtime retention endpoint URL.", fs, func(ctx context.Context, args []string) error {
		if err := requireFlag(d, "--url", *realtimeURL); err != nil {
			return err
		}
		if err := storekitapi.ValidateRealtimeURL(*realtimeURL); err != nil {
			return d.InvalidUsageError("--url " + strings.TrimPrefix(err.Error(), "realtime URL "))
		}
		client, _, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging endpoint set", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		result, err := client.SetRealtimeURL(requestCtx, *realtimeURL)
		if err != nil {
			return fmt.Errorf("storekit retention-messaging endpoint set: %w", err)
		}
		return printOutput(d, result, *output.Output, *output.Pretty, []string{"Endpoint URL"}, [][]string{{result.RealtimeURL}})
	})
}

func endpointDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging endpoint delete", flag.ExitOnError)
	confirm := fs.Bool("confirm", false, "Confirm endpoint URL deletion")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "delete", "asc storekit retention-messaging endpoint delete --environment ENV --confirm [flags]", "Delete the realtime retention endpoint URL.", fs, func(ctx context.Context, args []string) error {
		if err := d.RequireConfirm(*confirm); err != nil {
			return err
		}
		client, environment, err := resolveClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging endpoint delete", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		if err := client.DeleteRealtimeURL(requestCtx); err != nil {
			return fmt.Errorf("storekit retention-messaging endpoint delete: %w", err)
		}
		return printMutation(d, mutation("endpoint", "", "deleted", environment), *output.Output, *output.Pretty)
	})
}

func performanceCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "storekit retention-messaging performance",
		Name:        "performance",
		ShortUsage:  "asc storekit retention-messaging performance <subcommand> [flags]",
		ShortHelp:   "Start and inspect sandbox endpoint performance tests.",
		LongHelp: `Start and inspect Retention Messaging endpoint performance tests.

Apple exposes these operations only in the sandbox environment.`,
	},
		performanceStartCommand(d), performanceViewCommand(d), performanceWaitCommand(d),
	)
}

func performanceStartCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging performance start", flag.ExitOnError)
	originalTransactionID := fs.String("original-transaction-id", "", "Sandbox subscription original transaction ID")
	wait := fs.Bool("wait", false, "Wait until the performance test finishes")
	interval := fs.Duration("interval", 10*time.Second, "Polling interval when --wait is set (minimum 10s)")
	timeout := fs.Duration("timeout", 10*time.Minute, "Maximum wait time")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "start", "asc storekit retention-messaging performance start --original-transaction-id ID --environment sandbox [flags]", "Start a sandbox endpoint performance test.", fs, func(ctx context.Context, args []string) error {
		if err := requireFlag(d, "--original-transaction-id", *originalTransactionID); err != nil {
			return err
		}
		if !*wait && shared.FlagProvided(fs, "interval", "timeout") {
			return d.UsageError("--interval and --timeout require --wait")
		}
		if *wait {
			if err := validateWaitDurations(d, *interval, *timeout); err != nil {
				return err
			}
		}
		client, err := resolveSandboxClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging performance start", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		result, err := client.StartPerformanceTest(requestCtx, *originalTransactionID)
		cancel()
		if err != nil {
			return fmt.Errorf("storekit retention-messaging performance start: %w", err)
		}
		if *wait {
			final, err := waitForPerformance(ctx, d, client, result.RequestID, *interval, *timeout)
			if err != nil {
				if printErr := printPerformanceStart(d, result, *output.Output, *output.Pretty); printErr != nil {
					err = errors.Join(err, printErr)
				}
				err = fmt.Errorf("storekit retention-messaging performance start: performance test %q was started, but waiting for it ended: %w", result.RequestID, err)
				return shared.WithRecoveryHints(err, performanceWaitHint(d, fs, result.RequestID), performanceWaitFallbackHint)
			}
			return printWaitedPerformanceResult(d, final, *output.Output, *output.Pretty)
		}
		return printPerformanceStart(d, result, *output.Output, *output.Pretty)
	})
}

func printPerformanceStart(d *shared.Deps, result *storekitapi.PerformanceTestStartResponse, format string, pretty bool) error {
	return printOutput(d, result, format, pretty, []string{"Request ID"}, [][]string{{result.RequestID}})
}

const performanceWaitFallbackHint shared.JSONHint = "The test keeps running. To continue waiting, run `asc storekit retention-messaging performance wait --request-id REQUEST_ID --environment sandbox` with the same --storekit-profile and --bundle-id."

// performanceWaitHint names the command that continues waiting for requestID
// with the credentials flags of the start.
func performanceWaitHint(d *shared.Deps, fs *flag.FlagSet, requestID string) string {
	command := "asc storekit retention-messaging performance wait --environment sandbox"
	for _, selector := range []struct{ flag, value string }{
		{"--request-id", strings.TrimSpace(requestID)},
		{"--storekit-profile", d.TypedFlagValue(fs.Lookup("storekit-profile"))},
		{"--bundle-id", d.TypedFlagValue(fs.Lookup("bundle-id"))},
	} {
		if strings.TrimSpace(selector.value) == "" && selector.flag != "--request-id" {
			continue
		}
		quoted, ok := shared.ShellQuote(selector.value)
		if !ok || selector.value == "" {
			return string(performanceWaitFallbackHint)
		}
		command += " " + selector.flag + " " + quoted
	}
	return "The test keeps running. To continue waiting, run `" + command + "`."
}

func performanceViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging performance view", flag.ExitOnError)
	requestID := fs.String("request-id", "", "Performance test request ID")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "view", "asc storekit retention-messaging performance view --request-id ID --environment sandbox [flags]", "View a sandbox performance test result.", fs, func(ctx context.Context, args []string) error {
		if err := requireFlag(d, "--request-id", *requestID); err != nil {
			return err
		}
		client, err := resolveSandboxClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging performance view", err)
		}
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		result, err := client.GetPerformanceTestResult(requestCtx, *requestID)
		if err != nil {
			return fmt.Errorf("storekit retention-messaging performance view: %w", err)
		}
		if result.RequestID == "" {
			result.RequestID = strings.TrimSpace(*requestID)
		}
		return printWaitedPerformanceResult(d, result, *output.Output, *output.Pretty)
	})
}

func performanceWaitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit retention-messaging performance wait", flag.ExitOnError)
	requestID := fs.String("request-id", "", "Performance test request ID")
	interval := fs.Duration("interval", 10*time.Second, "Polling interval (minimum 10s)")
	timeout := fs.Duration("timeout", 10*time.Minute, "Maximum wait time")
	common := bindCommonFlags(fs)
	output := d.BindOutputFlags(fs)
	return leafCommand(d, "wait", "asc storekit retention-messaging performance wait --request-id ID --environment sandbox [flags]", "Wait for a sandbox performance test to finish.", fs, func(ctx context.Context, args []string) error {
		if err := requireFlag(d, "--request-id", *requestID); err != nil {
			return err
		}
		if err := validateWaitDurations(d, *interval, *timeout); err != nil {
			return err
		}
		client, err := resolveSandboxClient(ctx, d, common)
		if err != nil {
			return usageOrWrap(d, "storekit retention-messaging performance wait", err)
		}
		result, err := waitForPerformance(ctx, d, client, *requestID, *interval, *timeout)
		if err != nil {
			return fmt.Errorf("storekit retention-messaging performance wait: %w", err)
		}
		return printWaitedPerformanceResult(d, result, *output.Output, *output.Pretty)
	})
}

func leafCommand(d *shared.Deps, name, usage, help string, fs *flag.FlagSet, exec func(context.Context, []string) error) *ffcli.Command {
	return &ffcli.Command{Name: name, ShortUsage: usage, ShortHelp: help, FlagSet: fs, UsageFunc: d.DefaultUsageFunc, Exec: exec}
}

func requireFlag(d *shared.Deps, name, value string) error {
	if strings.TrimSpace(value) == "" {
		return d.RequiredFlag(name)
	}
	return nil
}

func validateUUIDFlag(d *shared.Deps, name, value string) error {
	_, err := parseUUIDFlag(d, name, value)
	return err
}

func parseUUIDFlag(d *shared.Deps, name, value string) (string, error) {
	value = strings.TrimSpace(value)
	parsed, err := uuid.Parse(value)
	// Parse drops the first and last of 38 characters without checking that
	// they are braces; Validate checks them.
	if err != nil || uuid.Validate(value) != nil {
		return "", d.InvalidUsageError(name + " must be a UUID")
	}
	return parsed.String(), nil
}

// usageOrWrap reports a client setup error as a usage error when it is about
// the command's input, such as a missing or invalid flag or conflicting or
// incomplete credentials, and as a command failure otherwise.
func usageOrWrap(d *shared.Deps, command string, err error) error {
	if diagnostic, ok := shared.DiagnosticFromError(err); ok {
		switch diagnostic.Code.ErrorType() {
		case shared.DiagnosticRequiredInputMissing, shared.DiagnosticInvalidInput, shared.DiagnosticConflictingInput:
			return d.UsageErr(err)
		}
	}
	if _, ok := errors.AsType[*shared.InvalidFlagValueError](err); ok {
		return d.UsageErr(err)
	}
	return fmt.Errorf("%s: %w", command, err)
}

func resolveSandboxClient(ctx context.Context, d *shared.Deps, common commonFlags) (*storekitapi.Client, error) {
	environment, err := resolveEnvironment(common.Environment)
	if err != nil {
		return nil, err
	}
	if environment != storekitapi.Sandbox {
		return nil, &shared.InvalidFlagValueError{Flag: "--environment", Allowed: []string{string(storekitapi.Sandbox)}, Message: "performance tests require --environment sandbox"}
	}
	client, _, err := resolveClient(ctx, d, common)
	return client, err
}

func mutation(resource, identifier, action string, environment storekitapi.Environment) storekitapi.MutationResult {
	return storekitapi.MutationResult{Resource: resource, Identifier: strings.TrimSpace(identifier), Action: action, Environment: environment, Success: true}
}

func printMutation(d *shared.Deps, result storekitapi.MutationResult, format string, pretty bool) error {
	return printOutput(d, result, format, pretty,
		[]string{"Resource", "Identifier", "Action", "Environment", "Success"},
		[][]string{{result.Resource, result.Identifier, result.Action, string(result.Environment), boolString(result.Success)}})
}

func readPNG(path string, size storekitapi.ImageSize) ([]byte, error) {
	data, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return nil, fmt.Errorf("--file: %w", err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("--file must be a valid PNG: %w", err)
	}
	if err := validateImageDimensions(config.Width, config.Height, size); err != nil {
		return nil, err
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("--file must be a valid PNG: %w", err)
	}
	if hasTransparency(decoded) {
		return nil, fmt.Errorf("--file must not contain transparency")
	}
	return data, nil
}

func validateImageDimensions(width, height int, size storekitapi.ImageSize) error {
	switch size {
	case storekitapi.ImageSizeFull:
		if width != 3840 || height < 160 || height > 2160 {
			return fmt.Errorf("--file must be 3840 pixels wide and 160-2160 pixels high for FULL_SIZE (got %dx%d)", width, height)
		}
	case storekitapi.ImageSizeUniversalAsset:
		if width != 5244 || height != 2950 {
			return fmt.Errorf("--file must be 5244x2950 pixels for UNIVERSAL_ASSET (got %dx%d)", width, height)
		}
	case storekitapi.ImageSizeBulletPoint:
		if width != 1024 || height != 1024 {
			return fmt.Errorf("--file must be 1024x1024 pixels for BULLET_POINT (got %dx%d)", width, height)
		}
	}
	return nil
}

func hasTransparency(decoded image.Image) bool {
	bounds := decoded.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			_, _, _, alpha := decoded.At(x, y).RGBA()
			if alpha != 0xffff {
				return true
			}
		}
	}
	return false
}

func readMessage(path string) (storekitapi.Message, error) {
	file, err := os.Open(strings.TrimSpace(path))
	if err != nil {
		return storekitapi.Message{}, fmt.Errorf("--file: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
	decoder.DisallowUnknownFields()
	var message storekitapi.Message
	if err := decoder.Decode(&message); err != nil {
		return storekitapi.Message{}, fmt.Errorf("--file must contain a valid retention message JSON object: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return storekitapi.Message{}, fmt.Errorf("--file must contain exactly one JSON object")
	}
	if err := storekitapi.ValidateMessage(message); err != nil {
		return storekitapi.Message{}, fmt.Errorf("--file: %w", err)
	}
	return message, nil
}

func validateDefaultInvocation(d *shared.Deps, productID, locale string) error {
	if err := requireFlag(d, "--product-id", productID); err != nil {
		return err
	}
	return requireFlag(d, "--locale", locale)
}

func validateWaitDurations(d *shared.Deps, interval, timeout time.Duration) error {
	if interval < 10*time.Second {
		return d.InvalidUsageError("--interval must be at least 10s for the sandbox rate limit")
	}
	if timeout <= 0 {
		return d.InvalidUsageError("--timeout must be positive")
	}
	return nil
}

func waitForPerformance(ctx context.Context, d *shared.Deps, client *storekitapi.Client, requestID string, interval, timeout time.Duration) (*storekitapi.PerformanceTestResult, error) {
	waitCtx, cancel := context.WithTimeout(shared.ContextWithoutTimeout(ctx), timeout)
	defer cancel()
	var retryAt time.Time
	result, err := asc.PollUntilTolerant(waitCtx, interval, func(ctx context.Context) (*storekitapi.PerformanceTestResult, bool, error) {
		requestCtx, requestCancel := d.Timeout(ctx)
		defer requestCancel()
		result, err := client.GetPerformanceTestResult(requestCtx, requestID)
		if err != nil {
			if apiErr, ok := errors.AsType[*storekitapi.APIError](err); ok {
				retryAt = apiErr.RetryAfter
			}
			return nil, false, err
		}
		if result.RequestID == "" {
			result.RequestID = strings.TrimSpace(requestID)
		}
		return result, !strings.EqualFold(result.Result, "PENDING"), nil
	}, asc.PollOptions{
		Tolerate:     isTransientPerformanceWaitError,
		Stderr:       d.IO.ErrOut,
		NextInterval: func(int) time.Duration { return max(interval, time.Until(retryAt)) },
	})
	if err != nil && waitCtx.Err() != nil {
		return nil, fmt.Errorf("timed out waiting for performance test %q: %w", requestID, waitCtx.Err())
	}
	return result, err
}

// isTransientPerformanceWaitError extends asc.IsTransientWaitError to the
// StoreKit client's errors, which keep their own type. A rate limit is
// temporary whatever delay it asks for, because the wait honors that delay.
func isTransientPerformanceWaitError(ctx context.Context, err error) bool {
	if apiErr, ok := errors.AsType[*storekitapi.APIError](err); ok {
		return asc.IsRetryableStatus(apiErr.StatusCode) || apiErr.StatusCode >= 500
	}
	return errfmt.IsNetworkFailure(err) || errors.Is(err, io.ErrUnexpectedEOF) || asc.IsTransientWaitError(ctx, err)
}

func printPerformanceResult(d *shared.Deps, result *storekitapi.PerformanceTestResult, format string, pretty bool) error {
	return printOutput(d, result, format, pretty,
		[]string{"Request ID", "Result", "Success Rate", "Pending"},
		[][]string{{result.RequestID, result.Result, fmt.Sprintf("%d", result.SuccessRate), fmt.Sprintf("%d", result.NumPending)}})
}

func printWaitedPerformanceResult(d *shared.Deps, result *storekitapi.PerformanceTestResult, format string, pretty bool) error {
	if err := printPerformanceResult(d, result, format, pretty); err != nil {
		return err
	}
	return performanceResultError(result)
}

func performanceResultError(result *storekitapi.PerformanceTestResult) error {
	switch strings.ToUpper(result.Result) {
	case "PASS", "PENDING":
		return nil
	case "FAIL":
		return fmt.Errorf("performance test %q failed", result.RequestID)
	default:
		return fmt.Errorf("performance test %q has no known result (%q), so it is not known whether it passed", result.RequestID, result.Result)
	}
}
