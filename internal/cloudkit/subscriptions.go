package cloudkit

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// SubscriptionsClient lists, views and deletes CloudKit subscriptions.
// WebServicesClient reaches the public database; DatabaseClient reaches every
// database but cannot create subscriptions, because Apple's database API has
// no route for it.
type SubscriptionsClient interface {
	Name() string
	// ListSubscriptions returns Apple's list response body.
	ListSubscriptions(ctx context.Context, scope Scope) (json.RawMessage, error)
	// ViewSubscription returns Apple's response body for one subscription,
	// or an error matching asc.ErrNotFound when it does not exist.
	ViewSubscription(ctx context.Context, scope Scope, id string) (json.RawMessage, error)
	// DeleteSubscription deletes id. Apple reports success for an ID that
	// does not exist, so callers view it first.
	DeleteSubscription(ctx context.Context, scope Scope, id string) error
}

var (
	_ SubscriptionsClient = (*WebServicesClient)(nil)
	_ SubscriptionsClient = (*DatabaseClient)(nil)
)

// Subscription is the part of a subscription the CLI shows in tables. It
// reads both Web Services and user-token bodies.
type Subscription struct {
	ID         string
	Type       string
	RecordType string
	Zone       string
	FiresOn    []string
}

// UnmarshalJSON reads a Web Services or user-token subscription dictionary.
func (s *Subscription) UnmarshalJSON(data []byte) error {
	var raw struct {
		SubscriptionID   string   `json:"subscriptionID"`
		UserTokenID      string   `json:"subscriptionId"`
		SubscriptionType string   `json:"subscriptionType"`
		Type             string   `json:"type"`
		FiresOn          []string `json:"firesOn"`
		Query            struct {
			RecordType string `json:"recordType"`
		} `json:"query"`
		ZoneID struct {
			ZoneName string `json:"zoneName"`
		} `json:"zoneID"`
		Zone struct {
			ZoneName string `json:"zoneName"`
		} `json:"zone"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = Subscription{
		ID:         sanitize(cmp.Or(raw.SubscriptionID, raw.UserTokenID)),
		Type:       sanitize(strings.ToLower(cmp.Or(raw.SubscriptionType, raw.Type))),
		RecordType: sanitize(raw.Query.RecordType),
		Zone:       sanitize(cmp.Or(raw.ZoneID.ZoneName, raw.Zone.ZoneName)),
	}
	for _, event := range raw.FiresOn {
		s.FiresOn = append(s.FiresOn, sanitize(strings.ToLower(event)))
	}
	return nil
}

// DecodeSubscriptions reads the subscriptions of a list or view body:
// {"subscriptions": [...]} or the user-token view's {"subscription": {...}}.
func DecodeSubscriptions(body json.RawMessage) ([]Subscription, error) {
	var envelope struct {
		Subscriptions []Subscription `json:"subscriptions"`
		Subscription  *Subscription  `json:"subscription"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode CloudKit subscriptions: %w", err)
	}
	if envelope.Subscription != nil {
		return append(envelope.Subscriptions, *envelope.Subscription), nil
	}
	return envelope.Subscriptions, nil
}

// QuerySubscription is a query subscription to create.
type QuerySubscription struct {
	ID               string
	RecordType       string
	Filters          []Filter
	FiresOn          []string
	FiresOnce        bool
	AlertBody        string
	SoundName        string
	ShouldBadge      bool
	ContentAvailable bool
}

var firesOnEvents = []string{"create", "update", "delete"}

// ParseFiresOn parses a comma-separated list of create, update and delete.
func ParseFiresOn(value string) ([]string, error) {
	seen := map[string]bool{}
	for part := range strings.SplitSeq(value, ",") {
		event := strings.ToLower(strings.TrimSpace(part))
		if event == "" {
			continue
		}
		if event != "create" && event != "update" && event != "delete" {
			return nil, fmt.Errorf("--fires-on: %q is not create, update or delete", strings.TrimSpace(part))
		}
		seen[event] = true
	}
	var events []string
	for _, e := range firesOnEvents {
		if seen[e] {
			events = append(events, e)
		}
	}
	if len(events) == 0 {
		return nil, errors.New("--fires-on must list one or more of create, update, delete")
	}
	return events, nil
}

// WebServicesBody returns the subscriptions/modify subscription dictionary
// of s.
func (s QuerySubscription) WebServicesBody() map[string]any {
	query := map[string]any{"recordType": s.RecordType}
	if len(s.Filters) > 0 {
		filters := make([]webFilter, len(s.Filters))
		for i, f := range s.Filters {
			filters[i] = webFilter{FieldName: f.FieldName, Comparator: f.Comparator, FieldValue: map[string]any{"value": f.Value}}
		}
		query["filterBy"] = filters
	}
	body := map[string]any{
		"subscriptionID":   s.ID,
		"subscriptionType": "query",
		"query":            query,
		"firesOn":          s.FiresOn,
		"firesOnce":        s.FiresOnce,
	}
	info := map[string]any{}
	if s.AlertBody != "" {
		info["alertBody"] = s.AlertBody
	}
	if s.SoundName != "" {
		info["soundName"] = s.SoundName
	}
	if s.ShouldBadge {
		info["shouldBadge"] = true
	}
	if s.ContentAvailable {
		info["shouldSendContentAvailable"] = true
	}
	if len(info) > 0 {
		body["notificationInfo"] = info
	}
	return body
}

// SubscriptionError is Apple's error for one subscription in a lookup or
// modify response that otherwise succeeded.
type SubscriptionError struct {
	ID              string
	ServerErrorCode string
	Reason          string
}

func (e *SubscriptionError) Error() string {
	return fmt.Sprintf("CloudKit subscription %q: %s: %s", e.ID, e.ServerErrorCode, e.Reason)
}

// HTTPStatusCode reports BAD_REQUEST as 400 for exit codes, as the record
// commands report Apple's HTTP 400.
func (e *SubscriptionError) HTTPStatusCode() int {
	if e.ServerErrorCode == "BAD_REQUEST" {
		return http.StatusBadRequest
	}
	return 0
}

// Is reports NOT_FOUND as asc.ErrNotFound and a rejected key as ErrAuth.
func (e *SubscriptionError) Is(target error) bool {
	switch target {
	case asc.ErrNotFound:
		return e.ServerErrorCode == "NOT_FOUND"
	case ErrAuth:
		return isAuthServerErrorCode(e.ServerErrorCode)
	}
	return false
}

func webSubscriptionsSubpath(scope Scope, operation string) string {
	return fmt.Sprintf("/database/1/%s/%s/%s/subscriptions/%s", url.PathEscape(scope.Container), url.PathEscape(scope.Environment), scope.Database, operation)
}

// ListSubscriptions sends GET subscriptions/list.
func (c *WebServicesClient) ListSubscriptions(ctx context.Context, scope Scope) (json.RawMessage, error) {
	subpath := webSubscriptionsSubpath(scope, "list")
	headers, err := SignRequest(c.key, c.keyID, c.now(), subpath, nil)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+subpath, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create CloudKit request: %w", err)
	}
	req.Header = headers
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CloudKit request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := readWebResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseWebServicesError(resp.StatusCode, body, resp.Header.Get("Retry-After"))
	}
	return body, nil
}

// ViewSubscription sends subscriptions/lookup for id.
func (c *WebServicesClient) ViewSubscription(ctx context.Context, scope Scope, id string) (json.RawMessage, error) {
	payload := map[string]any{"subscriptions": []map[string]string{{"subscriptionID": id}}}
	return c.modifyOne(readonly.WithReadIntent(ctx), scope, "lookup", payload)
}

// CreateSubscription creates s. Apple replaces an existing subscription with
// the same ID, so callers check for one first.
func (c *WebServicesClient) CreateSubscription(ctx context.Context, scope Scope, s QuerySubscription) (json.RawMessage, error) {
	payload := map[string]any{"operations": []map[string]any{{"operationType": "create", "subscription": s.WebServicesBody()}}}
	return c.modifyOne(ctx, scope, "modify", payload)
}

// DeleteSubscription sends a subscriptions/modify delete for id.
func (c *WebServicesClient) DeleteSubscription(ctx context.Context, scope Scope, id string) error {
	payload := map[string]any{"operations": []map[string]any{{"operationType": "delete", "subscription": map[string]string{"subscriptionID": id}}}}
	_, err := c.modifyOne(ctx, scope, "modify", payload)
	return err
}

// modifyOne posts a single-subscription lookup or modify request and turns
// Apple's per-subscription error into an error.
func (c *WebServicesClient) modifyOne(ctx context.Context, scope Scope, operation string, payload any) (json.RawMessage, error) {
	var body json.RawMessage
	if err := c.do(ctx, webSubscriptionsSubpath(scope, operation), payload, &body); err != nil {
		return nil, err
	}
	var envelope struct {
		Subscriptions []struct {
			SubscriptionID  string `json:"subscriptionID"`
			ServerErrorCode string `json:"serverErrorCode"`
			Reason          string `json:"reason"`
		} `json:"subscriptions"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode CloudKit response: %w", err)
	}
	if len(envelope.Subscriptions) != 1 {
		return nil, fmt.Errorf("CloudKit returned %d subscriptions, want 1", len(envelope.Subscriptions))
	}
	if got := envelope.Subscriptions[0]; got.ServerErrorCode != "" {
		return nil, &SubscriptionError{ID: sanitize(got.SubscriptionID), ServerErrorCode: sanitize(got.ServerErrorCode), Reason: sanitize(got.Reason)}
	}
	return body, nil
}

func subscriptionsPath(scope Scope, id string) (string, error) {
	suffix := "/subscriptions"
	if id != "" {
		segment, err := PathSegment("id", id)
		if err != nil {
			return "", err
		}
		suffix += "/" + segment
	}
	return databasePath(scope, suffix)
}

// ListSubscriptions sends GET .../subscriptions.
func (c *DatabaseClient) ListSubscriptions(ctx context.Context, scope Scope) (json.RawMessage, error) {
	return c.getSubscriptions(ctx, scope, "")
}

// ViewSubscription sends GET .../subscriptions/{id}.
func (c *DatabaseClient) ViewSubscription(ctx context.Context, scope Scope, id string) (json.RawMessage, error) {
	return c.getSubscriptions(ctx, scope, id)
}

func (c *DatabaseClient) getSubscriptions(ctx context.Context, scope Scope, id string) (json.RawMessage, error) {
	path, err := subscriptionsPath(scope, id)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// DeleteSubscription sends DELETE .../subscriptions/{id}.
func (c *DatabaseClient) DeleteSubscription(ctx context.Context, scope Scope, id string) error {
	path, err := subscriptionsPath(scope, id)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil, nil)
}
