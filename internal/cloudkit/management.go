package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const (
	managementBaseURL     = "https://api.icloud.apple.com"
	managementTokenHeader = "X-Apple-CloudKit-Management-Token"
	maxManagementResponse = 32 << 20
)

// ManagementClient calls the CloudKit management API with a management token.
type ManagementClient struct {
	token      string
	httpClient *http.Client
}

// NewManagementClient reads the management token from CLOUDKIT_MANAGEMENT_TOKEN
// and sends requests through transport.
func NewManagementClient(transport http.RoundTripper) (*ManagementClient, error) {
	token := strings.TrimSpace(os.Getenv(envManagementToken))
	if token == "" {
		return nil, fmt.Errorf("%w: set %s", ErrManagementAPIAuth, envManagementToken)
	}
	return &ManagementClient{
		token: token,
		httpClient: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// ManagementAPIError is a non-2xx response from the CloudKit management API.
type ManagementAPIError struct {
	StatusCode  int
	Reason      string
	Message     string
	RequestUUID string
}

func (e *ManagementAPIError) Error() string {
	parts := []string{fmt.Sprintf("CloudKit management API HTTP %d", e.StatusCode)}
	if e.Reason != "" {
		parts = append(parts, e.Reason)
	}
	if e.Message != "" {
		parts = append(parts, e.Message)
	} else if text := http.StatusText(e.StatusCode); text != "" {
		parts = append(parts, text)
	}
	msg := strings.Join(parts, ": ")
	if e.RequestUUID != "" {
		msg += " (request " + e.RequestUUID + ")"
	}
	return msg
}

func (e *ManagementAPIError) HTTPStatusCode() int { return e.StatusCode }

func (c *ManagementClient) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	requestURL := managementBaseURL + path
	if len(query) > 0 {
		requestURL += "?" + query.Encode()
	}
	if err := readonly.Check(ctx, method, readonly.Target(requestURL)); err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode CloudKit request: %w", err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, reader)
	if err != nil {
		return fmt.Errorf("create CloudKit request: %w", err)
	}
	req.Header.Set(managementTokenHeader, c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("CloudKit request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManagementResponse+1))
	if err != nil {
		return fmt.Errorf("read CloudKit response: %w", err)
	}
	if len(data) > maxManagementResponse {
		return fmt.Errorf("CloudKit response exceeds %d bytes", maxManagementResponse)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := parseManagementError(resp.StatusCode, data)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: %w", ErrManagementAPIAuth, apiErr)
		}
		return apiErr
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode CloudKit response: %w", err)
	}
	return nil
}

func parseManagementError(status int, data []byte) *ManagementAPIError {
	var body struct {
		Reason      string `json:"reason"`
		Message     string `json:"message"`
		Detailed    string `json:"detailedMessage"`
		RequestUUID string `json:"requestUuid"`
	}
	_ = json.Unmarshal(data, &body)
	message := body.Detailed
	if message == "" {
		message = body.Message
	}
	clean := func(s string) string { return strings.TrimSpace(asc.SanitizeTerminalText(s)) }
	return &ManagementAPIError{
		StatusCode:  status,
		Reason:      clean(body.Reason),
		Message:     clean(message),
		RequestUUID: clean(body.RequestUUID),
	}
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

// ListTeams returns the raw body of GET /users/current/teams.
func (c *ManagementClient) ListTeams(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, "/users/current/teams", nil, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ListContainers returns the raw body of GET /teams/{teamId}/containers. With
// paginate, it follows nextKey and returns the first page's body holding every
// page's containers, without nextKey or previousKey.
func (c *ManagementClient) ListContainers(ctx context.Context, teamID string, limit int, paginate bool) (json.RawMessage, error) {
	path := "/teams/" + url.PathEscape(teamID) + "/containers"
	return c.collectPages(ctx, http.MethodGet, path, limit, nil, "containers", paginate)
}

// DatabaseLogsQuery is the request body of a CloudKit database logs query. Its
// keys are the CKDBLogsRequestBody fields; values pass through unchanged.
type DatabaseLogsQuery struct {
	EarliestTime  string `json:"earliestTime,omitempty"`
	LatestTime    string `json:"latestTime,omitempty"`
	Database      string `json:"database,omitempty"`
	UserID        string `json:"userId,omitempty"`
	OperationType string `json:"operationType,omitempty"`
	Error         string `json:"error,omitempty"`
}

// QueryDatabaseLogs returns the raw body of POST
// /v1/logs/database/teams/{teamId}/containers/{containerId}/environments/{environment}/logs.
// The POST only reads, so it is allowed in read-only mode. With paginate, it
// follows nextKey and returns the first page's body holding every page's logs,
// without nextKey or previousKey.
func (c *ManagementClient) QueryDatabaseLogs(ctx context.Context, teamID, containerID, environment string, query DatabaseLogsQuery, limit int, paginate bool) (json.RawMessage, error) {
	path := "/v1/logs/database/teams/" + url.PathEscape(teamID) +
		"/containers/" + url.PathEscape(containerID) +
		"/environments/" + url.PathEscape(environment) + "/logs"
	return c.collectPages(readonly.WithReadIntent(ctx), http.MethodPost, path, limit, query, "logs", paginate)
}

// collectPages sends one request, or with paginate follows nextKey through
// startingAfterKey and merges every page's itemsKey array into the first page.
func (c *ManagementClient) collectPages(ctx context.Context, method, path string, limit int, body any, itemsKey string, paginate bool) (json.RawMessage, error) {
	var first map[string]json.RawMessage
	var all []json.RawMessage
	startingAfter := ""
	seen := map[string]bool{}
	for {
		query := url.Values{}
		if limit > 0 {
			query.Set("limit", fmt.Sprint(limit))
		}
		if startingAfter != "" {
			query.Set("startingAfterKey", startingAfter)
		}
		var raw json.RawMessage
		if err := c.do(ctx, method, path, query, body, &raw); err != nil {
			return nil, err
		}
		if !paginate {
			return raw, nil
		}
		var page map[string]json.RawMessage
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("decode CloudKit response: %w", err)
		}
		if page == nil {
			return nil, fmt.Errorf("decode CloudKit response: %s page is null", itemsKey)
		}
		var items []json.RawMessage
		if rawItems, ok := page[itemsKey]; ok && string(rawItems) != "null" {
			if err := json.Unmarshal(rawItems, &items); err != nil {
				return nil, fmt.Errorf("decode CloudKit response: %w", err)
			}
		}
		var nextKey string
		if rawNext, ok := page["nextKey"]; ok && string(rawNext) != "null" {
			if err := json.Unmarshal(rawNext, &nextKey); err != nil {
				return nil, fmt.Errorf("decode CloudKit response: %w", err)
			}
		}
		if first == nil {
			first = page
		}
		all = append(all, items...)
		if nextKey == "" {
			break
		}
		if seen[nextKey] {
			return nil, fmt.Errorf("CloudKit %s pagination repeated nextKey %q", itemsKey, nextKey)
		}
		seen[nextKey] = true
		startingAfter = nextKey
	}
	if all == nil {
		all = []json.RawMessage{}
	}
	items, err := json.Marshal(all)
	if err != nil {
		return nil, err
	}
	first[itemsKey] = items
	delete(first, "nextKey")
	delete(first, "previousKey")
	return json.Marshal(first)
}
