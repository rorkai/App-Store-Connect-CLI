package storekit

import (
	"context"
	"encoding/json"
	"net/http"
)

// AdvancedCommerceRequestInfo identifies an Advanced Commerce API request.
// Reuse RequestReferenceID only to retry a request with an uncertain outcome.
type AdvancedCommerceRequestInfo struct {
	RequestReferenceID string `json:"requestReferenceId"`
	AppAccountToken    string `json:"appAccountToken,omitempty"`
	ConsistencyToken   string `json:"consistencyToken,omitempty"`
}

// AdvancedCommerceCancelRequest turns off automatic renewal.
type AdvancedCommerceCancelRequest struct {
	RequestInfo AdvancedCommerceRequestInfo `json:"requestInfo"`
	Storefront  string                      `json:"storefront,omitempty"`
}

// AdvancedCommerceRevokeRequest ends a subscription immediately, or revokes
// unclaimed seats of a multiseat purchase when RevokeSeatQuantity is set.
type AdvancedCommerceRevokeRequest struct {
	RefundReason            string                      `json:"refundReason"`
	RefundRiskingPreference bool                        `json:"refundRiskingPreference"`
	RefundType              string                      `json:"refundType"`
	RequestInfo             AdvancedCommerceRequestInfo `json:"requestInfo"`
	RevokeSeatQuantity      *int                        `json:"revokeSeatQuantity,omitempty"`
	Storefront              string                      `json:"storefront,omitempty"`
}

// AdvancedCommerceRefundItem describes the SKU to refund. RefundAmount is in
// milliunits of the currency and applies only to CUSTOM refunds.
type AdvancedCommerceRefundItem struct {
	SKU          string `json:"SKU"`
	RefundAmount *int64 `json:"refundAmount,omitempty"`
	RefundReason string `json:"refundReason"`
	RefundType   string `json:"refundType"`
	Revoke       bool   `json:"revoke"`
}

// AdvancedCommerceRefundRequest is the v2 Request Transaction Refund body.
type AdvancedCommerceRefundRequest struct {
	Currency                string                      `json:"currency,omitempty"`
	RefundItem              AdvancedCommerceRefundItem  `json:"refundItem"`
	RefundRiskingPreference *bool                       `json:"refundRiskingPreference,omitempty"`
	RequestInfo             AdvancedCommerceRequestInfo `json:"requestInfo"`
	Storefront              string                      `json:"storefront,omitempty"`
}

// GetAdvancedCommerceBundleItems returns the items of a bundle transaction.
func (c *Client) GetAdvancedCommerceBundleItems(ctx context.Context, transactionID string) (json.RawMessage, error) {
	path, err := pathWithID("advancedCommerce/v2/bundleItems/details/", "transaction ID", transactionID)
	if err != nil {
		return nil, err
	}
	return c.getJSON(ctx, path, nil)
}

// CancelAdvancedCommerceSubscription turns off automatic renewal; the
// customer keeps access until the end of the current period.
func (c *Client) CancelAdvancedCommerceSubscription(ctx context.Context, transactionID string, request AdvancedCommerceCancelRequest) (json.RawMessage, error) {
	return c.postAdvancedCommerce(ctx, "advancedCommerce/v1/subscription/cancel/", transactionID, request)
}

// RevokeAdvancedCommerceSubscription ends a subscription immediately with a
// full or prorated refund.
func (c *Client) RevokeAdvancedCommerceSubscription(ctx context.Context, transactionID string, request AdvancedCommerceRevokeRequest) (json.RawMessage, error) {
	return c.postAdvancedCommerce(ctx, "advancedCommerce/v1/subscription/revoke/", transactionID, request)
}

// RequestAdvancedCommerceRefund requests a refund for a one-time charge or
// subscription transaction.
func (c *Client) RequestAdvancedCommerceRefund(ctx context.Context, transactionID string, request AdvancedCommerceRefundRequest) (json.RawMessage, error) {
	return c.postAdvancedCommerce(ctx, "advancedCommerce/v2/transaction/requestRefund/", transactionID, request)
}

func (c *Client) postAdvancedCommerce(ctx context.Context, prefix, transactionID string, request any) (json.RawMessage, error) {
	path, err := pathWithID(prefix, "transaction ID", transactionID)
	if err != nil {
		return nil, err
	}
	var response json.RawMessage
	err = c.sendJSON(ctx, http.MethodPost, path, request, &response)
	return response, err
}
