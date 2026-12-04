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

//nolint:unparam // body carries JSON request payloads for management endpoints that take one.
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
		if err := c.do(ctx, http.MethodGet, path, query, nil, &raw); err != nil {
			return nil, err
		}
		if !paginate {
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

// SchemaDiff is the part of the schema diff response the CLI reads. Field
// names come from cktool's CKDBSchemaDiffResponse type.
type SchemaDiff struct {
	DevelopmentSchemaUUID string                `json:"developmentSchemaUUID"`
	ProductionSchemaUUID  string                `json:"productionSchemaUUID"`
	RecordTypeOperations  []RecordTypeOperation `json:"recordTypeOperations"`
	RoleOperations        []RoleOperation       `json:"roleOperations"`
}

// HasOperations reports whether promoting the development schema would change production.
func (d SchemaDiff) HasOperations() bool {
	return len(d.RecordTypeOperations) > 0 || len(d.RoleOperations) > 0
}

// RecordTypeOperation is one record type change in a SchemaDiff.
type RecordTypeOperation struct {
	RecordTypeName string            `json:"recordTypeName"`
	OperationType  string            `json:"operationType"`
	Fields         []json.RawMessage `json:"fields"`
}

// RoleOperation is one security role change in a SchemaDiff.
type RoleOperation struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	OperationType string `json:"operationType"`
}

func pathSegment(name, value string) (string, error) {
	if value == "" || value == "." || value == ".." {
		return "", fmt.Errorf("invalid CloudKit %s %q", name, value)
	}
	return url.PathEscape(value), nil
}

func schemaPath(teamID, containerID string) (string, error) {
	team, err := pathSegment("team ID", teamID)
	if err != nil {
		return "", err
	}
	container, err := pathSegment("container", containerID)
	if err != nil {
		return "", err
	}
	return "/v1/database/teams/" + team + "/containers/" + container + "/schema", nil
}

// SchemaDiff returns the raw body of GET .../schema/diff, which compares the
// development schema with production.
func (c *ManagementClient) SchemaDiff(ctx context.Context, teamID, containerID string) (json.RawMessage, error) {
	path, err := schemaPath(teamID, containerID)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, path+"/diff", nil, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// PromoteSchema asks CloudKit to deploy the development schema identified by
// schemaUUID to production and returns the response body, which may be empty.
func (c *ManagementClient) PromoteSchema(ctx context.Context, teamID, containerID, schemaUUID string) (json.RawMessage, error) {
	path, err := schemaPath(teamID, containerID)
	if err != nil {
		return nil, err
	}
	uuid, err := pathSegment("schema UUID", schemaUUID)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodPost, path+"/"+uuid+"/promote", nil, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}
