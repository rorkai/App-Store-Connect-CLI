package asc

import (
	"fmt"
	"strings"
)

// WebhookEnsureAction is what "asc webhooks ensure" did to the webhook.
type WebhookEnsureAction string

const (
	WebhookEnsureActionCreated   WebhookEnsureAction = "created"
	WebhookEnsureActionUpdated   WebhookEnsureAction = "updated"
	WebhookEnsureActionUnchanged WebhookEnsureAction = "unchanged"
)

// WebhookEnsureResult is the receipt of "asc webhooks ensure".
type WebhookEnsureResult struct {
	Action     WebhookEnsureAction `json:"action"`
	WebhookID  string              `json:"webhookId"`
	AppID      string              `json:"appId"`
	URL        string              `json:"url"`
	Enabled    bool                `json:"enabled"`
	EventTypes []WebhookEventType  `json:"eventTypes"`
}

func webhookEnsureResultRows(result *WebhookEnsureResult) ([]string, [][]string) {
	events := make([]string, 0, len(result.EventTypes))
	for _, event := range result.EventTypes {
		events = append(events, string(event))
	}
	headers := []string{"Action", "Webhook ID", "App ID", "URL", "Enabled", "Event Types"}
	rows := [][]string{{
		string(result.Action),
		result.WebhookID,
		result.AppID,
		result.URL,
		fmt.Sprintf("%t", result.Enabled),
		strings.Join(events, ","),
	}}
	return headers, rows
}
