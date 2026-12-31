package webhooks

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newWebhooksEnsureCommand returns the webhooks ensure subcommand.
func newWebhooksEnsureCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("ensure", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	endpointURL := fs.String("url", "", "Webhook endpoint URL to match")
	name := fs.String("name", "", "Webhook name (default: the URL host on create)")
	secretEnv := fs.String("secret-env", "", "Environment variable holding the webhook secret (required to create)")
	events := shared.BindOnceCSVFlag(fs, "events", "Webhook event types (comma-separated)")
	shared.ReplacingListFlags(fs, "events")
	confirm := fs.Bool("confirm", false, "Confirm creating or updating the webhook")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "ensure",
		ShortUsage: "asc webhooks ensure --app APP_ID --url URL --events EVENTS [--secret-env VAR] --confirm [flags]",
		ShortHelp:  "Create or update the app's webhook for a URL.",
		LongHelp: `Create or update the app's webhook for a URL.

Lists the app's webhooks and matches one by URL (scheme and host case are
ignored; path and query must match exactly). Creates it when none matches,
otherwise enables it and sets its event types (and --name when given). Prints
action created, updated, or unchanged. The secret is only sent on create; use
"asc webhooks update --secret" to rotate it.

Examples:
  ASC_WEBHOOK_SECRET=... asc webhooks ensure --app "APP_ID" --url "https://example.com/webhook" --events "BUILD_UPLOAD_STATE_UPDATED" --secret-env ASC_WEBHOOK_SECRET --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}
			trimmedURL := strings.TrimSpace(*endpointURL)
			if trimmedURL == "" {
				return d.RequiredFlag("--url")
			}
			if strings.TrimSpace(events.String()) == "" {
				return d.RequiredFlag("--events")
			}
			eventTypes, err := normalizeWebhookEvents(events.String())
			if err != nil {
				return fmt.Errorf("webhooks ensure: %w", d.UsageErr(err))
			}
			var secret string
			secretEnvSet, nameSet := false, false
			fs.Visit(func(f *flag.Flag) {
				secretEnvSet = secretEnvSet || f.Name == "secret-env"
				nameSet = nameSet || f.Name == "name"
			})
			if nameSet && strings.TrimSpace(*name) == "" {
				return d.InvalidUsageError("--name cannot be blank")
			}
			if envName := strings.TrimSpace(*secretEnv); secretEnvSet {
				if envName == "" {
					return d.UsageError("--secret-env requires an environment variable name")
				}
				secret = d.Getenv(envName)
				if secret == "" {
					return d.MissingUsageErrorf("--secret-env %s: environment variable is not set or empty", envName)
				}
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("webhooks ensure: %w", err)
			}
			readCtx, cancelRead := d.Timeout(ctx)
			defer cancelRead()

			firstPage, err := client.GetAppWebhooks(readCtx, resolvedAppID, asc.Limit[asc.WebhooksOption](webhooksMaxLimit))
			if err != nil {
				return fmt.Errorf("webhooks ensure: failed to list webhooks: %w", err)
			}
			allPages, err := asc.PaginateAll(readCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return client.GetAppWebhooks(ctx, resolvedAppID, asc.NextURL[asc.WebhooksOption](nextURL))
			})
			if err != nil {
				return fmt.Errorf("webhooks ensure: failed to list webhooks: %w", err)
			}
			existing, ok := allPages.(*asc.WebhooksResponse)
			if !ok {
				return fmt.Errorf("webhooks ensure: unexpected list response %T", allPages)
			}

			var matches []asc.Resource[asc.WebhookAttributes]
			for _, webhook := range existing.Data {
				if sameWebhookURL(webhook.Attributes.URL, trimmedURL) {
					matches = append(matches, webhook)
				}
			}
			if len(matches) > 1 {
				return fmt.Errorf("webhooks ensure: %d webhooks match --url %s; delete the extras with \"asc webhooks delete\"", len(matches), trimmedURL)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			result := &asc.WebhookEnsureResult{AppID: resolvedAppID, URL: trimmedURL, Enabled: true, EventTypes: eventTypes}
			if len(matches) == 0 {
				if secret == "" {
					return d.MissingUsageErrorf("--secret-env is required to create a webhook for %s", trimmedURL)
				}
				webhookName := strings.TrimSpace(*name)
				if webhookName == "" {
					webhookName = webhookNameFromURL(trimmedURL)
				}
				created, err := client.CreateWebhook(requestCtx, resolvedAppID, asc.WebhookCreateAttributes{
					Enabled:    true,
					EventTypes: eventTypes,
					Name:       webhookName,
					Secret:     secret,
					URL:        trimmedURL,
				})
				if err != nil {
					return fmt.Errorf("webhooks ensure: failed to create: %w", err)
				}
				result.Action = asc.WebhookEnsureActionCreated
				result.WebhookID = created.Data.ID
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}

			match := matches[0]
			result.WebhookID = match.ID
			if secret != "" {
				fmt.Fprintf(d.IO.ErrOut, "Note: webhook %s already exists, so --secret-env was not sent; to rotate its secret run: asc webhooks update --webhook-id %q --secret \"$%s\"\n", match.ID, match.ID, strings.TrimSpace(*secretEnv))
			}
			attrs := asc.WebhookUpdateAttributes{}
			changed := false
			if !match.Attributes.Enabled {
				enabled := true
				attrs.Enabled = &enabled
				changed = true
			}
			if !sameWebhookEventTypes(match.Attributes.EventTypes, eventTypes) {
				attrs.EventTypes = eventTypes
				changed = true
			}
			if webhookName := strings.TrimSpace(*name); webhookName != "" && webhookName != match.Attributes.Name {
				attrs.Name = &webhookName
				changed = true
			}
			if !changed {
				result.Action = asc.WebhookEnsureActionUnchanged
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}
			if _, err := client.UpdateWebhook(requestCtx, match.ID, attrs); err != nil {
				return fmt.Errorf("webhooks ensure: failed to update: %w", err)
			}
			result.Action = asc.WebhookEnsureActionUpdated
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

func sameWebhookEventTypes(current, want []asc.WebhookEventType) bool {
	a := slices.Clone(current)
	b := slices.Clone(want)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

func sameWebhookURL(a, b string) bool {
	if a == b {
		return true
	}
	pa, errA := url.Parse(a)
	pb, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	for _, parsed := range []*url.URL{pa, pb} {
		parsed.Scheme = strings.ToLower(parsed.Scheme)
		parsed.Host = strings.ToLower(parsed.Host)
	}
	return pa.String() == pb.String()
}

func webhookNameFromURL(raw string) string {
	if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return raw
}
