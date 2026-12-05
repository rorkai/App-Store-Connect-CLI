package cloudkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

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
