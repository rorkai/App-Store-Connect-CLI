package cloudkit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

// Caller returns the user record name CloudKit Web Services signs the key's
// requests as (GET users/caller): the record of the developer who created
// the key.
func (c *WebServicesClient) Caller(ctx context.Context, container, environment string) (string, error) {
	subpath := fmt.Sprintf("/database/1/%s/%s/public/users/caller", url.PathEscape(container), url.PathEscape(environment))
	data, err := c.doGet(ctx, subpath)
	if err != nil {
		return "", err
	}
	var body struct {
		UserRecordName string `json:"userRecordName"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return "", fmt.Errorf("decode CloudKit response: %w", err)
	}
	return sanitize(body.UserRecordName), nil
}
