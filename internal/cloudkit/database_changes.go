package cloudkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// ZoneChanges runs the database-wide change feed of a private or shared
// database from changeToken (empty for the whole history): the zones created,
// changed or deleted since. With paginate it follows changeToken while Apple
// reports moreComing and returns every zone in one body holding the last
// changeToken.
func (c *DatabaseClient) ZoneChanges(ctx context.Context, scope Scope, changeToken string, limit int, paginate bool) (json.RawMessage, error) {
	path, err := databasePath(scope, "/changes")
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if limit > 0 {
		body["resultsLimit"] = limit
	}
	var zones []json.RawMessage
	for {
		if changeToken != "" {
			body["changeToken"] = changeToken
		}
		var raw json.RawMessage
		if err := c.do(readonly.WithReadIntent(ctx), http.MethodPost, path, nil, body, &raw); err != nil {
			return nil, err
		}
		if !paginate {
			return raw, nil
		}
		var page struct {
			Zones       []json.RawMessage `json:"zones"`
			MoreComing  bool              `json:"moreComing"`
			ChangeToken string            `json:"changeToken"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("decode CloudKit response: %w", err)
		}
		zones = append(zones, page.Zones...)
		previous := changeToken
		changeToken = page.ChangeToken
		if !page.MoreComing || changeToken == "" || changeToken == previous {
			if zones == nil {
				zones = []json.RawMessage{}
			}
			if changeToken == "" {
				changeToken = previous
			}
			return json.Marshal(map[string]any{"zones": zones, "moreComing": page.MoreComing, "changeToken": changeToken})
		}
	}
}

// Caller returns the user record name CloudKit Web Services signs the key's
// requests as (GET users/caller): the record of the developer who created
// the key.
func (c *WebServicesClient) Caller(ctx context.Context, container, environment string) (string, error) {
	subpath := fmt.Sprintf("/database/1/%s/%s/public/users/caller", url.PathEscape(container), url.PathEscape(environment))
	headers, err := SignRequest(c.key, c.keyID, c.now(), subpath, nil)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+subpath, nil)
	if err != nil {
		return "", fmt.Errorf("create CloudKit request: %w", err)
	}
	req.Header = headers
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("CloudKit request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxWebResponse))
	if err != nil {
		return "", fmt.Errorf("read CloudKit response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", parseWebServicesError(resp.StatusCode, data, resp.Header.Get("Retry-After"))
	}
	var body struct {
		UserRecordName string `json:"userRecordName"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return "", fmt.Errorf("decode CloudKit response: %w", err)
	}
	return sanitize(body.UserRecordName), nil
}
