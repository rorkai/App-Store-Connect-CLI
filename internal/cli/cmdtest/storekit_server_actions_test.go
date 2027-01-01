package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

// Regression: each action must wire the caller's flags to the exact Apple
// endpoint, preserve false/zero/omitted values, and print receipts only on success.
func TestStoreKitServerActionsRequestContracts(t *testing.T) {
	const requestID = "11111111-2222-4333-8444-555555555555"
	lineItemReport := `{"requestIdentifier":"` + requestID + `","externalPurchaseId":"EP-1","status":"LINE_ITEM","lineItems":[{"lineItemId":"L1","futureField":1,"description":"` + strings.Repeat("x", 1<<20) + `"}]}`
	lineItemReportPath := writeStoreKitTestFile(t, "report.json", lineItemReport)
	tests := []struct {
		name, method, path, body, response string
		status                             int
		production                         bool
		wantErr                            string
		args                               []string
		want                               map[string]any
	}{
		{
			name: "app transaction", method: "GET", path: "/inApps/v1/transactions/appTransactions/123", response: `{"signedAppTransactionInfo":"a.b.c","futureField":true}`, status: 200,
			args: []string{"app-transactions", "view", "--transaction-id", "123"}, want: map[string]any{"signedAppTransactionInfo": "a.b.c", "futureField": true},
		},
		{
			name: "seat claim", method: "POST", path: "/groups/v1/transactions/123/seats", body: `{"requestIdentifier":"claim-1","appTransactionId":"700"}`, response: `{"seatClaimId":"8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c"}`, status: 200,
			args: []string{"groups", "seats", "claim", "--original-transaction-id", "123", "--request-id", "claim-1", "--app-transaction-id", "700", "--confirm"}, want: map[string]any{"seatClaimId": "8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c"},
		},
		{
			name: "seat claim without customer", method: "POST", path: "/groups/v1/transactions/123/seats", body: `{"requestIdentifier":"claim-1"}`, response: `{"seatClaimId":"8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c"}`, status: 200,
			args: []string{"groups", "seats", "claim", "--original-transaction-id", "123", "--request-id", "claim-1", "--confirm"}, want: map[string]any{"seatClaimId": "8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c"},
		},
		{
			name: "seat unclaim", method: "DELETE", path: "/groups/v1/transactions/123/seats/8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c", status: 200,
			args: []string{"groups", "seats", "unclaim", "--original-transaction-id", "123", "--seat-claim-id", "8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c", "--confirm"}, want: map[string]any{"originalTransactionId": "123", "seatClaimId": "8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c", "unclaimed": true},
		},
		{
			name: "seat associate", method: "POST", path: "/groups/v1/transactions/123/seats/8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c/associate", body: `{"appTransactionId":"700"}`, status: 200,
			args: []string{"groups", "seats", "associate", "--original-transaction-id", "123", "--seat-claim-id", "8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c", "--app-transaction-id", "700", "--confirm"}, want: map[string]any{"originalTransactionId": "123", "seatClaimId": "8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c", "appTransactionId": "700", "associated": true},
		},
		{
			name: "account token", method: "PUT", path: "/inApps/v1/transactions/123/appAccountToken", body: `{"appAccountToken":"` + requestID + `"}`, status: 200,
			args: []string{"transactions", "set-account-token", "--original-transaction-id", "123", "--app-account-token", requestID, "--confirm"}, want: map[string]any{"originalTransactionId": "123", "appAccountToken": requestID, "updated": true},
		},
		{
			name: "account token non-JSON success", method: "PUT", path: "/inApps/v1/transactions/123/appAccountToken", body: `{"appAccountToken":"` + requestID + `"}`, response: "OK", status: 200,
			args: []string{"transactions", "set-account-token", "--original-transaction-id", "123", "--app-account-token", requestID, "--confirm"}, want: map[string]any{"originalTransactionId": "123", "appAccountToken": requestID, "updated": true},
		},
		{
			name: "consumption omitted percentage", method: "PUT", path: "/inApps/v2/transactions/consumption/123", body: `{"customerConsented":true,"deliveryStatus":"DELIVERED","sampleContentProvided":false,"refundPreference":"GRANT_PRORATED"}`, status: 202,
			args: []string{"transactions", "send-consumption", "--transaction-id", "123", "--customer-consented", "true", "--delivery-status", "delivered", "--sample-content-provided", "false", "--refund-preference", "grant_prorated", "--confirm"}, want: map[string]any{"transactionId": "123", "submitted": true},
		},
		{
			name: "consumption undelivered subscription", method: "PUT", path: "/inApps/v2/transactions/consumption/123", body: `{"customerConsented":true,"deliveryStatus":"UNDELIVERED_OTHER","sampleContentProvided":false}`, status: 202,
			args: []string{"transactions", "send-consumption", "--transaction-id", "123", "--customer-consented", "true", "--delivery-status", "UNDELIVERED_OTHER", "--sample-content-provided", "false", "--confirm"}, want: map[string]any{"transactionId": "123", "submitted": true},
		},
		{
			name: "consumption explicit zero", method: "PUT", path: "/inApps/v2/transactions/consumption/123", body: `{"customerConsented":true,"deliveryStatus":"UNDELIVERED_OTHER","sampleContentProvided":true,"consumptionPercentage":0}`, status: 202,
			args: []string{"transactions", "send-consumption", "--transaction-id", "123", "--customer-consented", "true", "--delivery-status", "UNDELIVERED_OTHER", "--sample-content-provided", "true", "--consumption-percentage", "0", "--confirm"}, want: map[string]any{"transactionId": "123", "submitted": true},
		},
		{
			name: "finish", method: "POST", path: "/inApps/v1/transactions/123/finish", status: 200,
			args: []string{"transactions", "finish", "--transaction-id", "123", "--confirm"}, want: map[string]any{"transactionId": "123", "finished": true},
		},
		{
			name: "individual extension unsuccessful", method: "PUT", path: "/inApps/v1/subscriptions/extend/123", body: `{"extendByDays":7,"extendReasonCode":0,"requestIdentifier":"incident-123"}`, response: `{"originalTransactionId":"123","success":false}`, status: 200, wantErr: "Apple did not extend the renewal date",
			args: []string{"subscriptions", "extend", "--original-transaction-id", "123", "--days", "7", "--reason", "0", "--request-id", "incident-123", "--confirm"}, want: map[string]any{"originalTransactionId": "123", "success": false},
		},
		{
			name: "bulk extension", method: "POST", path: "/inApps/v1/subscriptions/extend/mass", body: `{"extendByDays":90,"extendReasonCode":3,"requestIdentifier":"` + requestID + `","productId":"com.example.monthly","storefrontCountryCodes":["USA","GBR"]}`, response: `{"requestIdentifier":"` + requestID + `"}`, status: 200, production: true,
			args: []string{"subscriptions", "extend-all", "--product-id", "com.example.monthly", "--days", "90", "--reason", "3", "--request-id", requestID, "--storefront-country-codes", "usa,GBR", "--confirm"}, want: map[string]any{"requestIdentifier": requestID},
		},
		{
			name: "bulk all storefronts", method: "POST", path: "/inApps/v1/subscriptions/extend/mass", body: `{"extendByDays":1,"extendReasonCode":1,"requestIdentifier":"` + requestID + `","productId":"com.example.monthly"}`, response: `{"requestIdentifier":"` + requestID + `"}`, status: 200,
			args: []string{"subscriptions", "extend-all", "--product-id", "com.example.monthly", "--days", "1", "--reason", "1", "--request-id", requestID, "--confirm"}, want: map[string]any{"requestIdentifier": requestID},
		},
		{
			name: "bulk braced request id", method: "POST", path: "/inApps/v1/subscriptions/extend/mass", body: `{"extendByDays":1,"extendReasonCode":1,"requestIdentifier":"` + requestID + `","productId":"com.example.monthly"}`, response: `{"requestIdentifier":"` + requestID + `"}`, status: 200,
			args: []string{"subscriptions", "extend-all", "--product-id", "com.example.monthly", "--days", "1", "--reason", "1", "--request-id", "{" + strings.ToUpper(requestID) + "}", "--confirm"}, want: map[string]any{"requestIdentifier": requestID},
		},
		{
			name: "bulk status urn request id", method: "GET", path: "/inApps/v1/subscriptions/extend/mass/com.example.monthly/" + requestID, response: `{"requestIdentifier":"` + requestID + `","complete":false}`, status: 200,
			args: []string{"subscriptions", "extension-status", "--product-id", "com.example.monthly", "--request-id", "urn:uuid:" + requestID}, want: map[string]any{"requestIdentifier": requestID, "complete": false},
		},
		{
			name: "bulk incomplete status", method: "GET", path: "/inApps/v1/subscriptions/extend/mass/com.example.monthly/" + requestID, response: `{"requestIdentifier":"` + requestID + `","complete":false}`, status: 200,
			args: []string{"subscriptions", "extension-status", "--product-id", "com.example.monthly", "--request-id", requestID}, want: map[string]any{"requestIdentifier": requestID, "complete": false},
		},
		{
			name: "external purchase send report", method: "PUT", path: "/externalPurchase/v1/reports", body: lineItemReport, response: `{"requestIdentifier":"` + requestID + `"}`, status: 200, production: true,
			args: []string{"external-purchase", "send-report", "--file", lineItemReportPath, "--confirm"}, want: map[string]any{"requestIdentifier": requestID},
		},
		{
			name: "external purchase view report", method: "GET", path: "/externalPurchase/v1/reports/" + requestID, response: `{"report":{"requestIdentifier":"` + requestID + `","externalPurchaseId":"EP-1","status":"NO_LINE_ITEM"}}`, status: 200,
			args: []string{"external-purchase", "view-report", "--request-id", strings.ToUpper(requestID)}, want: map[string]any{"report": map[string]any{"requestIdentifier": requestID, "externalPurchaseId": "EP-1", "status": "NO_LINE_ITEM"}},
		},
		{
			name: "advanced commerce bundle items", method: "GET", path: "/advancedCommerce/v2/bundleItems/details/123", response: `{"items":[{"SKU":"BUNDLE","isUnbundleable":true,"bundleItems":[]}]}`, status: 200,
			args: []string{"advanced-commerce", "bundle-items", "--transaction-id", "123"}, want: map[string]any{"items": []any{map[string]any{"SKU": "BUNDLE", "isUnbundleable": true, "bundleItems": []any{}}}},
		},
		{
			name: "advanced commerce cancel", method: "POST", path: "/advancedCommerce/v1/subscription/cancel/123", body: `{"requestInfo":{"requestReferenceId":"` + requestID + `"},"storefront":"USA"}`, response: `{"signedTransactionInfo":"a.b.c","signedRenewalInfo":"d.e.f"}`, status: 200, production: true,
			args: []string{"advanced-commerce", "cancel", "--transaction-id", "123", "--request-reference-id", requestID, "--storefront", "usa", "--confirm"}, want: map[string]any{"signedTransactionInfo": "a.b.c", "signedRenewalInfo": "d.e.f"},
		},
		{
			name: "advanced commerce revoke seats", method: "POST", path: "/advancedCommerce/v1/subscription/revoke/123", body: `{"refundReason":"OTHER","refundRiskingPreference":false,"refundType":"PRORATED","requestInfo":{"requestReferenceId":"` + requestID + `","consistencyToken":"1.2.3"},"revokeSeatQuantity":2}`, response: `{"signedTransactionInfo":"a.b.c"}`, status: 200,
			args: []string{"advanced-commerce", "revoke", "--transaction-id", "123", "--refund-type", "prorated", "--refund-reason", "other", "--refund-risking-preference", "false", "--revoke-seat-quantity", "2", "--consistency-token", "1.2.3", "--request-reference-id", requestID, "--confirm"}, want: map[string]any{"signedTransactionInfo": "a.b.c"},
		},
		{
			name: "advanced commerce custom refund", method: "POST", path: "/advancedCommerce/v2/transaction/requestRefund/123", body: `{"currency":"USD","refundItem":{"SKU":"GOLD","refundAmount":0,"refundReason":"LEGAL","refundType":"CUSTOM","revoke":false},"refundRiskingPreference":true,"requestInfo":{"requestReferenceId":"` + requestID + `","appAccountToken":"` + requestID + `"}}`, response: `{"transactions":[]}`, status: 200,
			args: []string{"advanced-commerce", "refund", "--transaction-id", "123", "--sku", "GOLD", "--refund-type", "CUSTOM", "--refund-amount", "0", "--currency", "usd", "--refund-reason", "LEGAL", "--revoke", "false", "--refund-risking-preference", "true", "--app-account-token", requestID, "--request-reference-id", requestID, "--confirm"}, want: map[string]any{"transactions": []any{}},
		},
		{
			name: "advanced commerce full refund", method: "POST", path: "/advancedCommerce/v2/transaction/requestRefund/123", body: `{"refundItem":{"SKU":"GOLD","refundReason":"FULFILLMENT_ISSUE","refundType":"FULL","revoke":true},"requestInfo":{"requestReferenceId":"` + requestID + `"}}`, response: `{"transactions":[]}`, status: 200,
			args: []string{"advanced-commerce", "refund", "--transaction-id", "123", "--sku", "GOLD", "--refund-type", "FULL", "--refund-reason", "FULFILLMENT_ISSUE", "--revoke", "true", "--request-reference-id", requestID, "--confirm"}, want: map[string]any{"transactions": []any{}},
		},
		{
			name: "advanced commerce multibyte sku at limit", method: "POST", path: "/advancedCommerce/v2/transaction/requestRefund/123", body: `{"refundItem":{"SKU":"` + strings.Repeat("é", 128) + `","refundReason":"OTHER","refundType":"FULL","revoke":true},"requestInfo":{"requestReferenceId":"` + requestID + `"}}`, response: `{"transactions":[]}`, status: 200,
			args: []string{"advanced-commerce", "refund", "--transaction-id", "123", "--sku", strings.Repeat("é", 128), "--refund-type", "FULL", "--refund-reason", "OTHER", "--revoke", "true", "--request-reference-id", requestID, "--confirm"}, want: map[string]any{"transactions": []any{}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupStoreKitAuth(t)
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != tt.method || r.URL.Path != tt.path || r.URL.RawQuery != "" {
					t.Errorf("request=%s %s, want %s %s", r.Method, r.URL, tt.method, tt.path)
				}
				if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
					t.Error("missing bearer token")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if tt.body == "" {
					if len(body) != 0 {
						t.Errorf("unexpected body %q", body)
					}
				} else {
					var got, want any
					if err := json.Unmarshal(body, &got); err != nil {
						t.Errorf("request JSON: %v", err)
					}
					if err := json.Unmarshal([]byte(tt.body), &want); err != nil {
						t.Error(err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("body=%s want %s", body, tt.body)
					}
					if r.Header.Get("Content-Type") != "application/json" {
						t.Errorf("Content-Type=%q", r.Header.Get("Content-Type"))
					}
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.response)
			}))
			defer server.Close()
			transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				wantHost := "api.storekit-sandbox.apple.com"
				if tt.production {
					wantHost = "api.storekit.apple.com"
				}
				if r.URL.Host != wantHost {
					t.Errorf("host=%s want %s", r.URL.Host, wantHost)
				}
				cloned := r.Clone(r.Context())
				u := *r.URL
				cloned.URL = &u
				cloned.URL.Scheme = "http"
				cloned.URL.Host = strings.TrimPrefix(server.URL, "http://")
				return http.DefaultTransport.RoundTrip(cloned)
			})
			env := "sandbox"
			if tt.production {
				env = "production"
			}
			args := append([]string{"storekit"}, tt.args...)
			args = append(args, "--environment", env, "--output", "json")
			stdout, stderr, err := runRootWithHTTPTransport(t, unexpectedStoreKitASCClient(t), transport, args...)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("run error: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr) || rootcmd.ExitCodeFromError(err) != rootcmd.ExitError) {
				t.Fatalf("err=%v exit=%d want %q", err, rootcmd.ExitCodeFromError(err), tt.wantErr)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("JSON %q: %v", stdout, err)
			}
			if !reflect.DeepEqual(got, tt.want) || stderr != "" || calls != 1 {
				t.Fatalf("output=%#v stderr=%q calls=%d want=%#v", got, stderr, calls, tt.want)
			}
		})
	}
}

// Regression: invalid or unconfirmed writes must fail before credentials or HTTP.
func TestStoreKitServerActionsUsageErrors(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	report := func(body string) string { return writeStoreKitTestFile(t, "report.json", body) }
	validReport := report(`{"requestIdentifier":"` + id + `","externalPurchaseId":"EP-1","status":"NO_LINE_ITEM"}`)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"app transaction required", []string{"app-transactions", "view"}, "--transaction-id is required"},
		{"token original required", []string{"transactions", "set-account-token", "--app-account-token", id, "--confirm"}, "--original-transaction-id is required"},
		{"token uuid", []string{"transactions", "set-account-token", "--original-transaction-id", "1", "--app-account-token", "x" + id + "y", "--confirm"}, "--app-account-token must be a UUID"},
		{"token confirm", []string{"transactions", "set-account-token", "--original-transaction-id", "1", "--app-account-token", id}, "--confirm is required"},
		{"seat claim request required", []string{"groups", "seats", "claim", "--original-transaction-id", "1", "--confirm"}, "--request-id is required"},
		{"seat claim confirm", []string{"groups", "seats", "claim", "--original-transaction-id", "1", "--request-id", "claim-1"}, "--confirm is required"},
		{"seat unclaim uuid", []string{"groups", "seats", "unclaim", "--original-transaction-id", "1", "--seat-claim-id", "bad", "--confirm"}, "--seat-claim-id must be a UUID"},
		{"seat unclaim confirm", []string{"groups", "seats", "unclaim", "--original-transaction-id", "1", "--seat-claim-id", id}, "--confirm is required"},
		{"seat associate customer required", []string{"groups", "seats", "associate", "--original-transaction-id", "1", "--seat-claim-id", id, "--confirm"}, "--app-transaction-id is required"},
		{"seat associate confirm", []string{"groups", "seats", "associate", "--original-transaction-id", "1", "--seat-claim-id", id, "--app-transaction-id", "7"}, "--confirm is required"},
		{"finish confirm", []string{"transactions", "finish", "--transaction-id", "1"}, "--confirm is required"},
		{"consent required", []string{"transactions", "send-consumption", "--transaction-id", "1", "--delivery-status", "DELIVERED", "--sample-content-provided", "false", "--confirm"}, "--customer-consented must be explicitly true"},
		{"consent false", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "false", "--delivery-status", "DELIVERED", "--sample-content-provided", "false", "--confirm"}, "--customer-consented must be explicitly true"},
		{"sample required", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "true", "--delivery-status", "DELIVERED", "--confirm"}, "--sample-content-provided is required"},
		{"delivery required", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "true", "--sample-content-provided", "false", "--confirm"}, "--delivery-status is required"},
		{"delivery enum", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "true", "--sample-content-provided", "false", "--delivery-status", "OTHER", "--confirm"}, "--delivery-status must be one of"},
		{"percentage range", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "true", "--sample-content-provided", "false", "--delivery-status", "DELIVERED", "--consumption-percentage", "100001", "--confirm"}, "--consumption-percentage must be between 0 and 100000"},
		{"undelivered percentage", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "true", "--sample-content-provided", "false", "--delivery-status", "UNDELIVERED_OTHER", "--consumption-percentage", "1", "--confirm"}, "--consumption-percentage must be 0 when delivery status is not DELIVERED"},
		{"prorated zero", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "true", "--sample-content-provided", "false", "--delivery-status", "DELIVERED", "--refund-preference", "GRANT_PRORATED", "--consumption-percentage", "0", "--confirm"}, "--consumption-percentage must be between 1 and 99999 for GRANT_PRORATED"},
		{"prorated full before confirm", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "true", "--sample-content-provided", "false", "--delivery-status", "DELIVERED", "--refund-preference", "GRANT_PRORATED", "--consumption-percentage", "100000"}, "--consumption-percentage must be between 1 and 99999 for GRANT_PRORATED"},
		{"refund enum", []string{"transactions", "send-consumption", "--transaction-id", "1", "--customer-consented", "true", "--sample-content-provided", "false", "--delivery-status", "DELIVERED", "--refund-preference", "YES", "--confirm"}, "--refund-preference must be one of"},
		{"days range", []string{"subscriptions", "extend", "--original-transaction-id", "1", "--days", "91", "--reason", "3", "--request-id", "incident", "--confirm"}, "--days must be between 1 and 90"},
		{"reason required", []string{"subscriptions", "extend", "--original-transaction-id", "1", "--days", "7", "--request-id", "incident", "--confirm"}, "--reason is required"},
		{"reason range", []string{"subscriptions", "extend", "--original-transaction-id", "1", "--days", "7", "--reason", "4", "--request-id", "incident", "--confirm"}, "--reason must be between 0 and 3"},
		{"request required", []string{"subscriptions", "extend", "--original-transaction-id", "1", "--days", "7", "--reason", "3", "--confirm"}, "--request-id is required"},
		{"request length", []string{"subscriptions", "extend", "--original-transaction-id", "1", "--days", "7", "--reason", "3", "--request-id", strings.Repeat("a", 129), "--confirm"}, "--request-id must be at most 128 characters"},
		{"bulk uuid", []string{"subscriptions", "extend-all", "--product-id", "p", "--days", "7", "--reason", "3", "--request-id", "incident", "--confirm"}, "--request-id must be a UUID"},
		{"bulk country", []string{"subscriptions", "extend-all", "--product-id", "p", "--days", "7", "--reason", "3", "--request-id", id, "--storefront-country-codes", "US", "--confirm"}, "--storefront-country-codes must contain three-letter country codes"},
		{"bulk country before confirm", []string{"subscriptions", "extend-all", "--product-id", "p", "--days", "7", "--reason", "3", "--request-id", id, "--storefront-country-codes", "US"}, "--storefront-country-codes must contain three-letter country codes"},
		{"bulk empty countries", []string{"subscriptions", "extend-all", "--product-id", "p", "--days", "7", "--reason", "3", "--request-id", id, "--storefront-country-codes", "", "--confirm"}, "--storefront-country-codes must not be empty"},
		{"external file required", []string{"external-purchase", "send-report", "--confirm"}, "--file is required"},
		{"external confirm", []string{"external-purchase", "send-report", "--file", validReport}, "--confirm is required"},
		{"external single object", []string{"external-purchase", "send-report", "--file", report(`{"status":"NO_LINE_ITEM"} {}`), "--confirm"}, "--file: invalid JSON"},
		{"external request identifier", []string{"external-purchase", "send-report", "--file", report(`{"requestIdentifier":"bad","externalPurchaseId":"EP-1","status":"NO_LINE_ITEM"}`), "--confirm"}, "requestIdentifier must be a UUID"},
		{"external purchase id", []string{"external-purchase", "send-report", "--file", report(`{"requestIdentifier":"` + id + `","status":"NO_LINE_ITEM"}`), "--confirm"}, "externalPurchaseId is required"},
		{"external status", []string{"external-purchase", "send-report", "--file", report(`{"requestIdentifier":"` + id + `","externalPurchaseId":"EP-1","status":"DONE"}`), "--confirm"}, "status must be one of: LINE_ITEM, NO_LINE_ITEM, UNRECOGNIZED_TOKEN, DUPLICATE_TOKEN"},
		{"external line items required", []string{"external-purchase", "send-report", "--file", report(`{"requestIdentifier":"` + id + `","externalPurchaseId":"EP-1","status":"LINE_ITEM","lineItems":[]}`), "--confirm"}, "LINE_ITEM reports require a non-empty lineItems array"},
		{"external line items forbidden", []string{"external-purchase", "send-report", "--file", report(`{"requestIdentifier":"` + id + `","externalPurchaseId":"EP-1","status":"DUPLICATE_TOKEN","lineItems":[{}]}`), "--confirm"}, "lineItems is allowed only with status LINE_ITEM"},
		{"external view request id", []string{"external-purchase", "view-report", "--request-id", "bad"}, "--request-id must be a UUID"},
		{"advanced bundle transaction required", []string{"advanced-commerce", "bundle-items"}, "--transaction-id is required"},
		{"advanced reference required", []string{"advanced-commerce", "cancel", "--transaction-id", "1", "--confirm"}, "--request-reference-id is required"},
		{"advanced reference uuid", []string{"advanced-commerce", "cancel", "--transaction-id", "1", "--request-reference-id", "bad", "--confirm"}, "--request-reference-id must be a UUID"},
		{"advanced account token uuid", []string{"advanced-commerce", "cancel", "--transaction-id", "1", "--request-reference-id", id, "--app-account-token", "bad", "--confirm"}, "--app-account-token must be a UUID"},
		{"advanced storefront", []string{"advanced-commerce", "cancel", "--transaction-id", "1", "--request-reference-id", id, "--storefront", "US", "--confirm"}, "--storefront must be a three-letter country code"},
		{"advanced cancel confirm", []string{"advanced-commerce", "cancel", "--transaction-id", "1", "--request-reference-id", id}, "--confirm is required"},
		{"advanced decode table", []string{"advanced-commerce", "cancel", "--transaction-id", "1", "--request-reference-id", id, "--decode", "--output", "table", "--confirm"}, "--decode requires --output json"},
		{"revoke custom type", []string{"advanced-commerce", "revoke", "--transaction-id", "1", "--refund-type", "CUSTOM", "--refund-reason", "OTHER", "--refund-risking-preference", "true", "--request-reference-id", id, "--confirm"}, "--refund-type must be one of: FULL, PRORATED"},
		{"revoke reason enum", []string{"advanced-commerce", "revoke", "--transaction-id", "1", "--refund-type", "FULL", "--refund-reason", "BAD", "--refund-risking-preference", "true", "--request-reference-id", id, "--confirm"}, "--refund-reason must be one of"},
		{"revoke risking required", []string{"advanced-commerce", "revoke", "--transaction-id", "1", "--refund-type", "FULL", "--refund-reason", "OTHER", "--request-reference-id", id, "--confirm"}, "--refund-risking-preference is required"},
		{"revoke seats", []string{"advanced-commerce", "revoke", "--transaction-id", "1", "--refund-type", "FULL", "--refund-reason", "OTHER", "--refund-risking-preference", "true", "--revoke-seat-quantity", "0", "--request-reference-id", id, "--confirm"}, "--revoke-seat-quantity must be at least 1"},
		{"revoke seats above int32", []string{"advanced-commerce", "revoke", "--transaction-id", "1", "--refund-type", "FULL", "--refund-reason", "OTHER", "--refund-risking-preference", "true", "--revoke-seat-quantity", "2147483648", "--request-reference-id", id, "--confirm"}, "--revoke-seat-quantity must be at most 2147483647"},
		{"revoke simulate decline in production", []string{"advanced-commerce", "revoke", "--transaction-id", "1", "--refund-type", "FULL", "--refund-reason", "SIMULATE_REFUND_DECLINE", "--refund-risking-preference", "true", "--request-reference-id", id, "--environment", "production", "--confirm"}, "--refund-reason SIMULATE_REFUND_DECLINE requires --environment sandbox"},
		{"refund revoke required", []string{"advanced-commerce", "refund", "--transaction-id", "1", "--sku", "S", "--refund-reason", "OTHER", "--request-reference-id", id, "--refund-type", "FULL", "--confirm"}, "--revoke is required"},
		{"refund amount without custom", []string{"advanced-commerce", "refund", "--transaction-id", "1", "--sku", "S", "--refund-reason", "OTHER", "--request-reference-id", id, "--refund-type", "FULL", "--revoke", "true", "--refund-amount", "100", "--confirm"}, "--refund-amount is required for --refund-type CUSTOM and allowed only with it"},
		{"refund custom without amount before confirm", []string{"advanced-commerce", "refund", "--transaction-id", "1", "--sku", "S", "--refund-reason", "OTHER", "--request-reference-id", id, "--refund-type", "CUSTOM", "--revoke", "false"}, "--refund-amount is required for --refund-type CUSTOM and allowed only with it"},
		{"refund negative amount", []string{"advanced-commerce", "refund", "--transaction-id", "1", "--sku", "S", "--refund-reason", "OTHER", "--request-reference-id", id, "--refund-type", "CUSTOM", "--revoke", "false", "--refund-amount", "-1", "--confirm"}, "--refund-amount must not be negative"},
		{"refund currency", []string{"advanced-commerce", "refund", "--transaction-id", "1", "--sku", "S", "--refund-reason", "OTHER", "--request-reference-id", id, "--refund-type", "FULL", "--revoke", "true", "--currency", "dollars", "--confirm"}, "--currency must be a three-letter ISO 4217 code"},
		{"refund simulate decline in production", []string{"advanced-commerce", "refund", "--transaction-id", "1", "--sku", "S", "--refund-reason", "simulate_refund_decline", "--request-reference-id", id, "--refund-type", "FULL", "--revoke", "true", "--environment", "production", "--confirm"}, "--refund-reason SIMULATE_REFUND_DECLINE requires --environment sandbox"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupStoreKitAuth(t)
			transport := stubStoreKitTransport(t, func(r *http.Request) string { t.Errorf("unexpected HTTP %s", r.URL); return `{}` })
			args := append([]string{"storekit"}, tt.args...)
			if !slices.Contains(args, "--environment") {
				args = append(args, "--environment", "sandbox")
			}
			stdout, stderr, err := runRootWithHTTPTransport(t, unexpectedStoreKitASCClient(t), transport, args...)
			if !errors.Is(err, flag.ErrHelp) || stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Fatalf("stdout=%q stderr=%q err=%v want=%q", stdout, stderr, err, tt.want)
			}
		})
	}
}

// Regression: Apple responses and accepted-write receipts must render as
// table and markdown rows.
func TestStoreKitServerActionsHumanOutput(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	unrecognizedReport := writeStoreKitTestFile(t, "report.json", `{"requestIdentifier":"`+id+`","externalPurchaseId":"EP-1","status":"UNRECOGNIZED_TOKEN"}`)
	tests := []struct {
		name, format, response string
		args, want             []string
		warning                bool
	}{
		{"app transaction", "table", `{"signedAppTransactionInfo":"` + storeKitTestJWS(`{"appTransactionId":"123","bundleId":"com.example.app","originalApplicationVersion":"1.0","originalPurchaseDate":1788220800000,"receiptType":"Sandbox"}`) + `"}`, []string{"app-transactions", "view", "--transaction-id", "123"}, []string{"App Transaction ID", "Original App Version", "1.0", "com.example.app", "2026-09-01T00:00:00Z"}, true},
		{"bundle upgrade", "markdown", `{"signedTransactions":["` + storeKitTestJWS(`{"transactionId":"1","productId":"leaf","revocationReason":2}`) + `","` + storeKitTestJWS(`{"transactionId":"2","productId":"leaf","bundleProductId":"bundle"}`) + `","` + storeKitTestJWS(`{"transactionId":"3","revocationReason":0}`) + `"],"hasMore":false}`, []string{"transactions", "history", "--transaction-id", "1"}, []string{"|2 (upgraded to a bundle)||", "|bundle|", "|0 (other)||"}, true},
		{"left bundle", "markdown", `{"data":[{"subscriptionGroupIdentifier":"group","lastTransactions":[{"originalTransactionId":"1","status":2,"signedTransactionInfo":"` + storeKitTestJWS(`{"productId":"leaf","bundleProductId":"bundle"}`) + `","signedRenewalInfo":"` + storeKitTestJWS(`{"autoRenewStatus":0,"expirationIntent":6}`) + `"}]}]}`, []string{"subscriptions", "status", "--transaction-id", "1"}, []string{"|EXPIRED|leaf||false|6 (left the bundle)||bundle|"}, true},
		{"account token", "markdown", ``, []string{"transactions", "set-account-token", "--original-transaction-id", "123", "--app-account-token", id, "--confirm"}, []string{"|123|" + id + "|true|"}, false},
		{"consumption", "markdown", ``, []string{"transactions", "send-consumption", "--transaction-id", "123", "--customer-consented", "true", "--delivery-status", "DELIVERED", "--sample-content-provided", "false", "--confirm"}, []string{"|123|true|"}, false},
		{"finish", "markdown", ``, []string{"transactions", "finish", "--transaction-id", "123", "--confirm"}, []string{"|123|true|"}, false},
		{"single success", "table", `{"success":true,"originalTransactionId":"123","effectiveDate":1788220800000,"webOrderLineItemId":"456"}`, []string{"subscriptions", "extend", "--original-transaction-id", "123", "--days", "7", "--reason", "3", "--request-id", "incident", "--confirm"}, []string{"123", "true", "2026-09-01T00:00:00Z", "456"}, false},
		{"submission", "markdown", `{"requestIdentifier":"` + id + `"}`, []string{"subscriptions", "extend-all", "--product-id", "p", "--days", "7", "--reason", "3", "--request-id", id, "--confirm"}, []string{"|" + id + "|"}, false},
		{"completed status", "markdown", `{"requestIdentifier":"` + id + `","complete":true,"completeDate":1788220800000,"succeededCount":12,"failedCount":0}`, []string{"subscriptions", "extension-status", "--product-id", "p", "--request-id", id}, []string{"| " + id + " | true | 2026-09-01T00:00:00Z | 12 | 0 |"}, false},
		{"seats", "markdown", `{"availableSeatCount":0,"totalSeatCount":2,"assignedSeatClaimIds":["claim-1","claim-2"]}`, []string{"groups", "seats", "view", "--original-transaction-id", "123"}, []string{"|2|0|claim-1|", "|2|0|claim-2|"}, false},
		{"unclaimed seats", "markdown", `{"availableSeatCount":1,"totalSeatCount":2,"assignedSeatClaimIds":[]}`, []string{"groups", "seats", "view", "--original-transaction-id", "123"}, []string{"|2|1||"}, false},
		{"incomplete status", "markdown", `{"requestIdentifier":"` + id + `","complete":false}`, []string{"subscriptions", "extension-status", "--product-id", "p", "--request-id", id}, []string{"| " + id + " | false |  |  |  |"}, false},
		{"external send report", "markdown", `{"requestIdentifier":"` + id + `"}`, []string{"external-purchase", "send-report", "--file", unrecognizedReport, "--confirm"}, []string{"|" + id + "|"}, false},
		{"external view report", "markdown", `{"report":{"requestIdentifier":"` + id + `","externalPurchaseId":"EP-1","status":"LINE_ITEM","lineItems":[{},{}]}}`, []string{"external-purchase", "view-report", "--request-id", id}, []string{"|" + id + "|EP-1|LINE_ITEM|2|"}, false},
		{"advanced bundle items", "markdown", `{"items":[{"SKU":"BUNDLE","isUnbundleable":false,"bundleItems":[{"SKU":"A"},{"SKU":"B"}]}]}`, []string{"advanced-commerce", "bundle-items", "--transaction-id", "123"}, []string{"|BUNDLE|false|2|"}, false},
		{"advanced revoke", "table", `{"signedTransactionInfo":"` + storeKitTestJWS(`{"transactionId":"123","originalTransactionId":"100","productId":"com.example.base","revocationDate":1788220800000}`) + `","transactions":[{"signedTransactionInfo":"` + storeKitTestJWS(`{"transactionId":"124","productId":"com.example.item"}`) + `"}]}`, []string{"advanced-commerce", "revoke", "--transaction-id", "123", "--refund-type", "FULL", "--refund-reason", "OTHER", "--refund-risking-preference", "true", "--request-reference-id", id, "--confirm"}, []string{"com.example.base", "2026-09-01T00:00:00Z", "124", "com.example.item"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupStoreKitAuth(t)
			transport := stubStoreKitTransport(t, func(*http.Request) string { return tt.response })
			args := append([]string{"storekit"}, tt.args...)
			args = append(args, "--environment", "sandbox", "--output", tt.format)
			stdout, stderr := runStoreKitCommand(t, transport, args...)
			for _, want := range tt.want {
				actual := stdout
				if tt.format == "markdown" {
					actual = normalizeStoreKitMarkdown(actual)
					want = normalizeStoreKitMarkdown(want)
				}
				if !strings.Contains(actual, want) {
					t.Errorf("output=%q missing %q", stdout, want)
				}
			}
			if tt.warning {
				if !strings.Contains(stderr, "not signature-verified") {
					t.Errorf("stderr=%q", stderr)
				}
			} else if stderr != "" {
				t.Errorf("stderr=%q", stderr)
			}
		})
	}
}

// Regression: every new write must be refused locally in read-only mode and
// must never print a successful receipt after refusal or an Apple error.
func TestStoreKitServerActionsRefuseWritesAndPreserveAPIErrors(t *testing.T) {
	const id = "11111111-2222-4333-8444-555555555555"
	writes := [][]string{
		{"transactions", "set-account-token", "--original-transaction-id", "123", "--app-account-token", id},
		{"transactions", "finish", "--transaction-id", "123"},
		{"transactions", "send-consumption", "--transaction-id", "123", "--customer-consented", "true", "--delivery-status", "DELIVERED", "--sample-content-provided", "false"},
		{"subscriptions", "extend", "--original-transaction-id", "123", "--days", "7", "--reason", "3", "--request-id", "incident"},
		{"subscriptions", "extend-all", "--product-id", "p", "--days", "7", "--reason", "3", "--request-id", id},
	}
	for _, args := range writes {
		t.Run(args[1], func(t *testing.T) {
			setupStoreKitAuth(t)
			t.Setenv("ASC_READ_ONLY", "1")
			calls := 0
			transport := stubStoreKitTransport(t, func(*http.Request) string { calls++; return `{}` })
			command := append([]string{"storekit"}, args...)
			command = append(command, "--environment", "sandbox", "--confirm", "--output", "json")
			stdout, _, err := runRootWithHTTPTransport(t, unexpectedStoreKitASCClient(t), transport, command...)
			if !errors.Is(err, readonly.ErrRefused) || stdout != "" || calls != 0 {
				t.Fatalf("stdout=%q err=%v calls=%d", stdout, err, calls)
			}
		})
	}
	t.Run("API failure", func(t *testing.T) {
		setupStoreKitAuth(t)
		t.Setenv("ASC_READ_ONLY", "")
		transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 429, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"errorCode":4290000,"errorMessage":"Rate limit exceeded"}`))}, nil
		})
		stdout, _, err := runRootWithHTTPTransport(t, unexpectedStoreKitASCClient(t), transport, []string{"storekit", "transactions", "set-account-token", "--original-transaction-id", "123", "--app-account-token", "11111111-2222-4333-8444-555555555555", "--confirm", "--environment", "sandbox", "--output", "json"}...)
		var apiErr *storekitapi.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 429 || apiErr.Code != "4290000" || stdout != "" {
			t.Fatalf("stdout=%q err=%v", stdout, err)
		}
	})
}

// Regression: a claim whose answer is lost must be sent once and name its
// request ID, because a retry with a new ID claims a second seat. A refusal
// from Apple claimed nothing and needs no such advice.
func TestStoreKitSeatWriteFailuresNameTheSafeNextStep(t *testing.T) {
	claim := []string{"groups", "seats", "claim", "--request-id", "claim-1"}
	tests := []struct {
		name         string
		args         []string
		status       int
		body         string
		wantHint     string
		wantHintFree bool
	}{
		{name: "server error", args: claim, status: 500, body: `{"errorCode":5000001,"errorMessage":"An unknown error occurred. Please try again."}`, wantHint: "same --request-id claim-1:"},
		{name: "cut answer", args: claim, status: 200, body: `{"seatClaimId":`, wantHint: "same --request-id claim-1:"},
		{name: "no claim ID", args: claim, status: 200, body: `{}`, wantHint: "same --request-id claim-1:"},
		{name: "no seats", args: claim, status: 400, body: `{"errorCode":4000251,"errorMessage":"Invalid request. No available seats to claim on this subscription."}`, wantHintFree: true},
		{name: "unknown customer", args: append(slices.Clone(claim), "--app-transaction-id", "700"), status: 404, body: `{"errorCode":4040023,"errorMessage":"App transaction id not found."}`, wantHint: "asc storekit app-transactions view --transaction-id ID --environment production"},
		{name: "unknown claim", args: []string{"groups", "seats", "unclaim", "--seat-claim-id", "8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c"}, status: 404, body: `{"errorCode":4040025,"errorMessage":"Seat claim id not found."}`, wantHint: "asc storekit groups seats view"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupStoreKitAuth(t)
			calls := 0
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: tt.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tt.body))}, nil
			})
			args := append([]string{"storekit"}, tt.args...)
			args = append(args, "--original-transaction-id", "123", "--environment", "sandbox", "--confirm", "--output", "json")
			stdout, _, err := runRootWithHTTPTransport(t, unexpectedStoreKitASCClient(t), transport, args...)
			if err == nil || stdout != "" || calls != 1 {
				t.Fatalf("stdout=%q err=%v calls=%d", stdout, err, calls)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if ok == tt.wantHintFree || (ok && !strings.Contains(hinted.Hint, tt.wantHint)) {
				t.Fatalf("error = %v, hint = %+v, want hint %q", err, hinted, tt.wantHint)
			}
			_, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err)
			if want := strings.Contains(tt.wantHint, "--request-id claim-1"); unknown != want {
				t.Fatalf("unknown outcome = %v, want %v", unknown, want)
			}
		})
	}
}

// Regression: a claim whose ID could not be written must fail in every output
// format and name its request ID.
func TestStoreKitSeatClaimReportsFailedOutput(t *testing.T) {
	for _, format := range []string{"json", "table", "markdown"} {
		t.Run(format, func(t *testing.T) {
			setupStoreKitAuth(t)
			d, _, _ := newTestDeps(t, unexpectedStoreKitASCClient(t))
			d.IO.Out = &failingWriter{}
			d.HTTPTransport = func() http.RoundTripper {
				return roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"seatClaimId":"8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c"}`))}, nil
				})
			}
			args := []string{"storekit", "groups", "seats", "claim", "--original-transaction-id", "123", "--request-id", "claim-1", "--environment", "sandbox", "--confirm", "--output", format}
			root := rootcmd.RootCommandForArgs("1.2.3", d, args)
			if err := root.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := root.Run(context.Background())
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok || !strings.Contains(hinted.Hint, "same --request-id claim-1:") {
				t.Fatalf("error = %v, want the advice to repeat claim-1", err)
			}
		})
	}
}

// Regression: cancellation must reach the HTTP request, with no receipt.
func TestStoreKitServerActionCancellation(t *testing.T) {
	setupStoreKitAuth(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() })
	root := RootCommand("test")
	if err := root.Parse([]string{"storekit", "transactions", "set-account-token", "--original-transaction-id", "123", "--app-account-token", "11111111-2222-4333-8444-555555555555", "--confirm", "--environment", "sandbox"}); err != nil {
		t.Fatal(err)
	}
	var runErr error
	stdout, _ := captureOutput(t, func() { runErr = root.Run(ctx) })
	if !errors.Is(runErr, context.Canceled) || stdout != "" {
		t.Fatalf("stdout=%q err=%v", stdout, runErr)
	}
}

// Ignore renderer padding while preserving empty cells and column boundaries.
func normalizeStoreKitMarkdown(value string) string {
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		cells := strings.Split(line, "|")
		for j := range cells {
			cells[j] = strings.TrimSpace(cells[j])
		}
		lines[i] = strings.Join(cells, "|")
	}
	return strings.Join(lines, "\n")
}

func writeStoreKitTestFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStoreKitWritesRefuseFlagValues(t *testing.T) {
	runUsageExitCases(t, []usageExitCase{
		{
			name:    "octal refund amount",
			args:    []string{"storekit", "advanced-commerce", "refund", "--transaction-id", "1", "--sku", "GOLD", "--refund-type", "CUSTOM", "--refund-amount", "01250", "--currency", "USD", "--refund-reason", "OTHER", "--revoke", "false", "--request-reference-id", "11111111-2222-4333-8444-555555555555", "--environment", "sandbox", "--confirm"},
			deps:    true,
			wantErr: `invalid value "01250" for flag --refund-amount: must be a decimal number`,
		},
		{
			name:    "second seat claim",
			args:    []string{"storekit", "groups", "seats", "unclaim", "--original-transaction-id", "1", "--seat-claim-id", "11111111-2222-4333-8444-555555555555", "--seat-claim-id", "8a1f3c2e-5b7d-4e9a-b6c4-2d8f0e1a3b5c", "--environment", "sandbox", "--confirm"},
			deps:    true,
			wantErr: "--seat-claim-id takes one seat claim ID, but it was given more than once",
		},
	})
}
