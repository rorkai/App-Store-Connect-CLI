package storekit

import (
	"context"
	"encoding/json"
	"net/http"
)

// SendExternalPurchaseReport sends an External Purchase Server API report.
// The report is sent as given so line-item fields are never dropped.
func (c *Client) SendExternalPurchaseReport(ctx context.Context, report json.RawMessage) (json.RawMessage, error) {
	var response json.RawMessage
	err := c.sendJSON(ctx, http.MethodPut, "externalPurchase/v1/reports", report, &response)
	return response, err
}

// GetExternalPurchaseReport returns a report that Apple accepted earlier.
func (c *Client) GetExternalPurchaseReport(ctx context.Context, requestIdentifier string) (json.RawMessage, error) {
	path, err := pathWithID("externalPurchase/v1/reports/", "request identifier", requestIdentifier)
	if err != nil {
		return nil, err
	}
	return c.getJSON(ctx, path, nil)
}
