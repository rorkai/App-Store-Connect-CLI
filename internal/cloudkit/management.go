package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const (
	managementBaseURL     = "https://api.icloud.apple.com"
	managementTokenHeader = "X-Apple-CloudKit-Management-Token"
	maxManagementResponse = 32 << 20

	maxRetries      = 3
	maxRetryDelay   = time.Minute
	fallbackBackoff = time.Second
)

// ManagementClient calls the CloudKit management API with a management token.
type ManagementClient struct {
	token      string
	httpClient *http.Client
	after      func(time.Duration) <-chan time.Time
}

// NewManagementClient returns a client that sends token through transport and
// waits on after between retries of throttled reads.
func NewManagementClient(token string, transport http.RoundTripper, after func(time.Duration) <-chan time.Time) *ManagementClient {
	return &ManagementClient{
		token: token,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   asc.ResolveTimeout(),
			// A redirect would resend the token header to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		after: after,
	}
}

// get sends GET path?query and decodes the 2xx body into out.
func (c *ManagementClient) get(ctx context.Context, path string, query url.Values, out any) error {
	requestURL := managementBaseURL + path
	if len(query) > 0 {
		requestURL += "?" + query.Encode()
	}
	data, err := c.do(ctx, http.MethodGet, requestURL, "application/json", "", nil)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode CloudKit response: %w", err)
	}
	return nil
}

// do sends method requestURL with body and returns the 2xx body. It refuses a
// mutating method in read-only mode before sending anything. GETs and
// requests marked with readonly.WithReadIntent are retried on 429 and 503 up
// to maxRetries times, waiting for Apple's retryAfterSeconds or Retry-After;
// the error comes back at once when Apple asks for a longer wait than
// maxRetryDelay. Writes are never retried, because a write whose response was
// lost may already have been applied.
func (c *ManagementClient) do(ctx context.Context, method, requestURL, accept, contentType string, body []byte) ([]byte, error) {
	if err := readonly.Check(ctx, method, readonly.Target(requestURL)); err != nil {
		return nil, err
	}
	retryable := method == http.MethodGet || readonly.HasReadIntent(ctx)
	for attempt := 0; ; attempt++ {
		data, err := c.send(ctx, method, requestURL, accept, contentType, body)
		if err == nil {
			return data, nil
		}
		apiErr, ok := errors.AsType[*APIError](err)
		if !retryable || !ok || (apiErr.StatusCode != http.StatusTooManyRequests && apiErr.StatusCode != http.StatusServiceUnavailable) || attempt == maxRetries {
			return nil, err
		}
		delay := apiErr.RetryAfterDelay()
		if delay <= 0 {
			delay = fallbackBackoff << attempt
		}
		if delay > maxRetryDelay {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.after(delay):
		}
	}
}

func (c *ManagementClient) send(ctx context.Context, method, requestURL, accept, contentType string, body []byte) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, reader)
	if err != nil {
		return nil, fmt.Errorf("create CloudKit request: %w", err)
	}
	req.Header.Set(managementTokenHeader, c.token)
	req.Header.Set("Accept", accept)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CloudKit request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManagementResponse+1))
	if err != nil {
		return nil, fmt.Errorf("read CloudKit response: %w", err)
	}
	if len(data) > maxManagementResponse {
		return nil, fmt.Errorf("CloudKit response exceeds %d bytes", maxManagementResponse)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, resp.Header, data)
	}
	return data, nil
}

// parseAPIError builds the error for a non-2xx response. Apple sends the wait
// either as retryAfterSeconds in the body or as a Retry-After header; the body
// wins, and the header fills RetryAfterSeconds when the body omits it, so the
// retry loop and the caller read one field.
func parseAPIError(status int, header http.Header, data []byte) *APIError {
	var body struct {
		Message           string `json:"message"`
		Reason            string `json:"reason"`
		RequestUUID       string `json:"requestUuid"`
		RetryAfterSeconds int    `json:"retryAfterSeconds"`
	}
	_ = json.Unmarshal(data, &body)
	clean := func(s string) string { return strings.TrimSpace(asc.SanitizeTerminalText(s)) }
	return &APIError{
		StatusCode:        status,
		Message:           clean(body.Message),
		Reason:            clean(body.Reason),
		RequestUUID:       clean(body.RequestUUID),
		RetryAfterSeconds: retryAfterSeconds(body.RetryAfterSeconds, header),
	}
}

func retryAfterSeconds(bodySeconds int, header http.Header) int {
	if bodySeconds > 0 {
		return bodySeconds
	}
	delay := asc.ParseRetryAfter(header.Get("Retry-After"))
	if delay <= 0 {
		return 0
	}
	return int(1 + (delay-1)/time.Second)
}

// Team is one team in a TeamsResponse.
type Team struct {
	TeamID   string `json:"teamId"`
	TeamName string `json:"teamName"`
	TeamType string `json:"teamType,omitempty"`
}

// TeamsResponse is the body of GET /users/current/teams.
type TeamsResponse struct {
	Teams        []Team `json:"teams"`
	RecentTeamID string `json:"recentTeamId,omitempty"`
}

// Container is one container in a ContainersResponse.
type Container struct {
	ID       string `json:"id"`
	TeamID   string `json:"teamId"`
	Name     string `json:"name"`
	IsHidden bool   `json:"isHidden,omitempty"`
}

// ContainersQuery selects the containers GET /teams/{teamId}/containers returns.
type ContainersQuery struct {
	Query      string
	ShowHidden bool
	Limit      int
	Paginate   bool
}

// ListTeams returns the raw body of GET /users/current/teams.
func (c *ManagementClient) ListTeams(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.get(ctx, "/users/current/teams", nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ListContainers returns the raw body of GET /teams/{teamId}/containers. With
// Paginate, it follows nextKey and returns the first page's body holding every
// page's containers, without nextKey or previousKey.
func (c *ManagementClient) ListContainers(ctx context.Context, teamID string, opts ContainersQuery) (json.RawMessage, error) {
	segment, err := PathSegment("team-id", teamID)
	if err != nil {
		return nil, err
	}
	path := "/teams/" + segment + "/containers"
	var first map[string]json.RawMessage
	var all []json.RawMessage
	startingAfter := ""
	seen := map[string]bool{}
	for {
		query := url.Values{}
		if opts.Limit > 0 {
			query.Set("limit", strconv.Itoa(opts.Limit))
		}
		if opts.Query != "" {
			query.Set("q", opts.Query)
		}
		if opts.ShowHidden {
			query.Set("showHidden", "true")
		}
		if startingAfter != "" {
			query.Set("startingAfterKey", startingAfter)
		}
		var raw json.RawMessage
		if err := c.get(ctx, path, query, &raw); err != nil {
			return nil, err
		}
		if !opts.Paginate {
			return raw, nil
		}
		var page map[string]json.RawMessage
		var keys struct {
			NextKey    string            `json:"nextKey"`
			Containers []json.RawMessage `json:"containers"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("decode CloudKit response: %w", err)
		}
		if page == nil {
			return nil, fmt.Errorf("decode CloudKit response: containers page is null")
		}
		if err := json.Unmarshal(raw, &keys); err != nil {
			return nil, fmt.Errorf("decode CloudKit response: %w", err)
		}
		if first == nil {
			first = page
		}
		all = append(all, keys.Containers...)
		if keys.NextKey == "" {
			break
		}
		if seen[keys.NextKey] {
			return nil, fmt.Errorf("CloudKit containers pagination repeated nextKey %q", keys.NextKey)
		}
		seen[keys.NextKey] = true
		startingAfter = keys.NextKey
	}
	if all == nil {
		all = []json.RawMessage{}
	}
	containers, err := json.Marshal(all)
	if err != nil {
		return nil, err
	}
	first["containers"] = containers
	delete(first, "nextKey")
	delete(first, "previousKey")
	return json.Marshal(first)
}

// PathSegment escapes value for one URL path segment, rejecting values that
// are empty or would move up or stay in the path ("." and "..").
func PathSegment(flagName, value string) (string, error) {
	value = strings.TrimSpace(value)
	switch value {
	case "":
		return "", fmt.Errorf("--%s is %w", flagName, inputerror.ErrRequired)
	case ".", "..":
		return "", fmt.Errorf("--%s must not be %q or %q", flagName, ".", "..")
	}
	return url.PathEscape(value), nil
}

// ParseEnvironment maps the CLI's --environment value to the value CloudKit
// expects in paths. Apple answers 400 for lowercase environments.
func ParseEnvironment(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "development":
		return "DEVELOPMENT", nil
	case "production":
		return "PRODUCTION", nil
	}
	return "", fmt.Errorf("--environment must be development or production")
}
