package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

const (
	discordWebhookEnvVar = "ASC_DISCORD_WEBHOOK"
	teamsWebhookEnvVar   = "ASC_TEAMS_WEBHOOK"
	genericWebhookEnvVar = "ASC_NOTIFY_WEBHOOK"
)

var (
	discordWebhookHosts = map[string]bool{
		"discord.com": true, "discordapp.com": true, "ptb.discord.com": true, "canary.discord.com": true,
	}
	discordWebhookPathPattern = &lazyregexp.Regexp{Expr: `^/api(/v[0-9]+)?/webhooks/`}
)

// webhookTarget describes one notification service: how its webhook URL is
// found and checked, and how a message becomes its JSON body.
type webhookTarget struct {
	name         string
	label        string
	envVar       string
	webhookUsage string
	validate     func(string) error
	payload      func(Notification) any
}

var (
	slackTarget = webhookTarget{
		name:     "slack",
		label:    "Slack",
		envVar:   slackWebhookEnvVar,
		validate: validateSlackWebhookURL,
		payload: func(n Notification) any {
			return map[string]any{"text": n.Message}
		},
	}
	discordTarget = webhookTarget{
		name:         "discord",
		label:        "Discord",
		envVar:       discordWebhookEnvVar,
		webhookUsage: "Discord webhook URL (https://discord.com/api/webhooks/...; or set " + discordWebhookEnvVar + " env var)",
		validate:     validateDiscordWebhookURL,
		payload: func(n Notification) any {
			return map[string]any{"content": n.Message, "allowed_mentions": map[string]any{"parse": []string{}}}
		},
	}
	teamsTarget = webhookTarget{
		name:         "teams",
		label:        "Teams",
		envVar:       teamsWebhookEnvVar,
		webhookUsage: "Microsoft Teams Workflows or incoming webhook URL (https://...; or set " + teamsWebhookEnvVar + " env var)",
		validate:     func(raw string) error { return validateHTTPWebhookURL(raw, false) },
		payload:      teamsPayload,
	}
	genericTarget = webhookTarget{
		name:         "webhook",
		label:        "webhook",
		envVar:       genericWebhookEnvVar,
		webhookUsage: "HTTP endpoint that receives a JSON POST (https://..., or http:// on loopback; or set " + genericWebhookEnvVar + " env var)",
		validate:     func(raw string) error { return validateHTTPWebhookURL(raw, true) },
		payload: func(n Notification) any {
			body := make(map[string]any, len(n.Fields)+1)
			for key, value := range n.Fields {
				body[key] = value
			}
			body["message"] = n.Message
			return body
		},
	}
)

var sendTargets = []webhookTarget{slackTarget, discordTarget, teamsTarget, genericTarget}

// Notification is one message for Send. Fields are added next to "message"
// in the generic webhook body; chat targets send Message only.
type Notification struct {
	Message string
	Fields  map[string]any
}

// TargetNames lists the targets Send accepts.
func TargetNames() []string {
	names := make([]string, 0, len(sendTargets))
	for _, target := range sendTargets {
		names = append(names, target.name)
	}
	return names
}

// CheckTarget reports whether target is known, its environment variable
// holds a webhook URL that target accepts, and read-only mode allows the send.
func CheckTarget(target string) error {
	_, webhookURL, err := resolveSendTarget(target)
	if err != nil {
		return err
	}
	return readonly.Check(context.Background(), http.MethodPost, urlsanitize.RedactURLHostForError(webhookURL))
}

// Send posts n to target, reading the webhook URL from the target's
// environment variable.
func Send(ctx context.Context, d *shared.Deps, target string, n Notification) error {
	resolved, webhookURL, err := resolveSendTarget(target)
	if err != nil {
		return err
	}
	return postWebhook(ctx, d, resolved.name, webhookURL, resolved.payload(n), nil)
}

func resolveSendTarget(name string) (webhookTarget, string, error) {
	for _, target := range sendTargets {
		if target.name != name {
			continue
		}
		webhookURL := resolveWebhook("", target.envVar)
		if webhookURL == "" {
			return target, "", fmt.Errorf("%s target requires %s", target.name, target.envVar)
		}
		if err := target.validate(webhookURL); err != nil {
			return target, "", fmt.Errorf("%s %s", target.envVar, strings.TrimPrefix(err.Error(), "--webhook "))
		}
		return target, webhookURL, nil
	}
	return webhookTarget{}, "", fmt.Errorf("unknown target %q (want one of: %s)", name, strings.Join(TargetNames(), ", "))
}

func teamsPayload(n Notification) any {
	return map[string]any{
		"type": "message",
		"attachments": []map[string]any{{
			"contentType": "application/vnd.microsoft.card.adaptive",
			"content": map[string]any{
				"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
				"type":    "AdaptiveCard",
				"version": "1.4",
				"body": []map[string]any{{
					"type": "TextBlock",
					"text": n.Message,
					"wrap": true,
				}},
			},
		}},
	}
}

func newDiscordCommand(d *shared.Deps) *ffcli.Command {
	return newTargetCommand(d, discordTarget, `Send a message to a Discord channel via webhook.

The webhook URL can be provided via --webhook flag or ASC_DISCORD_WEBHOOK env var.

Examples:
  asc notify discord --webhook "https://discord.com/api/webhooks/..." --message "Build uploaded"
  ASC_DISCORD_WEBHOOK=$WEBHOOK asc notify discord --message "Review approved"`)
}

func newTeamsCommand(d *shared.Deps) *ffcli.Command {
	return newTargetCommand(d, teamsTarget, `Send a message to Microsoft Teams via webhook.

Posts an Adaptive Card message to a Teams Workflows webhook ("Post to a
channel when a webhook request is received") or an incoming webhook URL.
The webhook URL can be provided via --webhook flag or ASC_TEAMS_WEBHOOK env var.

Examples:
  asc notify teams --webhook "https://..." --message "Build uploaded"
  ASC_TEAMS_WEBHOOK=$WEBHOOK asc notify teams --message "Review approved"`)
}

func newWebhookCommand(d *shared.Deps) *ffcli.Command {
	return newTargetCommand(d, genericTarget, `Send a message to any HTTP endpoint as a JSON POST.

The request body is {"message": "..."} with Content-Type: application/json.
Any 2xx response counts as delivered; redirects are not followed.
The URL can be provided via --webhook flag or ASC_NOTIFY_WEBHOOK env var.
Plain http:// is accepted only for loopback hosts.

Examples:
  asc notify webhook --webhook "https://example.com/hooks/asc" --message "Build uploaded"
  asc notify webhook --message "Review approved" --header "Authorization: Bearer $TOKEN"`)
}

func newTargetCommand(d *shared.Deps, target webhookTarget, longHelp string) *ffcli.Command {
	fs := d.NewFlagSet("notify "+target.name, flag.ExitOnError)
	webhook := fs.String("webhook", "", target.webhookUsage)
	message := fs.String("message", "", "Message to send")
	var headerValues shared.MultiStringFlag
	if target.name == genericTarget.name {
		fs.Var(&headerValues, "header", "Request header in 'Key: Value' format (repeatable)")
	}

	return &ffcli.Command{
		Name:       target.name,
		ShortUsage: "asc notify " + target.name + " --webhook URL --message TEXT",
		ShortHelp:  "Send a message to " + target.label + " via webhook.",
		LongHelp:   longHelp,
		FlagSet:    fs,
		UsageFunc:  d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			webhookURL := resolveWebhook(*webhook, target.envVar)
			if webhookURL == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --webhook is required or set %s env var\n", target.envVar)
				return shared.MissingRequiredUsageError("--webhook")
			}
			if err := target.validate(webhookURL); err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, err.Error())
			}
			msg := strings.TrimSpace(*message)
			if msg == "" {
				return d.RequiredFlag("--message")
			}
			headers, err := parseHeaders(headerValues)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.NewReportedUsageError(shared.UsageErrorInvalidValue, err.Error())
			}
			if err := postWebhook(ctx, d, target.name, webhookURL, target.payload(Notification{Message: msg}), headers); err != nil {
				return err
			}
			fmt.Fprintf(d.IO.ErrOut, "Message sent to %s successfully\n", target.label)
			return nil
		},
	}
}

func parseHeaders(values []string) (http.Header, error) {
	headers := make(http.Header)
	for _, entry := range values {
		key, value, ok := strings.Cut(entry, ":")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" {
			return nil, fmt.Errorf("--header must be in 'Key: Value' format")
		}
		if strings.ContainsAny(key+value, "\r\n") {
			return nil, fmt.Errorf("--header cannot contain newlines")
		}
		headers.Add(key, value)
	}
	return headers, nil
}

// postWebhook sends payload as JSON to webhookURL. The URL path, query and
// header values are credentials, so errors name only the host and response
// bodies are scrubbed of them.
func postWebhook(ctx context.Context, d *shared.Deps, name, webhookURL string, payload any, headers http.Header) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("notify %s: failed to marshal payload: %w", name, err)
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	if err := readonly.Check(requestCtx, http.MethodPost, urlsanitize.RedactURLHostForError(webhookURL)); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("notify %s: failed to create request: %w", name, newSanitizedWebhookError("request creation", webhookURL, err))
	}
	req.Header.Set("Content-Type", "application/json")
	for key, values := range headers {
		req.Header[key] = values
	}

	resp, err := webhookClientWithoutRedirects(d).Do(req)
	if err != nil {
		return fmt.Errorf("notify %s: failed to send: %w", name, newSanitizedWebhookError("webhook POST", webhookURL, err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, slackWebhookMaxResponseBodyBytes))
		if readErr != nil {
			return fmt.Errorf("notify %s: failed to read response: %w", name, readErr)
		}
		message := redactWebhookSecretFromText(asc.SanitizeTerminalText(strings.TrimSpace(string(respBody))), webhookURL)
		for _, values := range headers {
			for _, value := range values {
				// Servers often echo only the credential, such as the token
				// after "Bearer", so each part of the value is a secret too.
				for _, secret := range append([]string{value}, strings.Fields(value)...) {
					if len(secret) >= 4 {
						message = strings.ReplaceAll(message, secret, urlsanitize.RedactedPlaceholder)
					}
				}
			}
		}
		if message == "" {
			return fmt.Errorf("notify %s: unexpected response %d", name, resp.StatusCode)
		}
		return fmt.Errorf("notify %s: unexpected response %d: %s", name, resp.StatusCode, message)
	}
	return nil
}

func validateDiscordWebhookURL(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Fragment != "" ||
		!discordWebhookHosts[strings.ToLower(parsed.Hostname())] || parsed.Port() != "" ||
		!discordWebhookPathPattern.MatchString(parsed.Path) {
		return fmt.Errorf("--webhook must be a Discord webhook URL (https://discord.com/api/webhooks/...)")
	}
	return nil
}

func validateHTTPWebhookURL(rawURL string, allowLoopbackHTTP bool) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("--webhook must be a valid https URL")
	}
	if parsed.User != nil {
		return fmt.Errorf("--webhook must not contain credentials")
	}
	if parsed.Fragment != "" {
		return fmt.Errorf("--webhook must not contain a fragment")
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" && allowLoopbackHTTP && isLocalhost(strings.ToLower(parsed.Hostname())) {
		return nil
	}
	return fmt.Errorf("--webhook must use https")
}
