package cmdtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

func runStoreKitDecode(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	d, stdout, stderr := newTestDeps(t, unexpectedStoreKitASCClient(t))
	d.IO.In = strings.NewReader(stdin)
	root := rootcmd.RootCommandWithDeps("1.2.3", d)
	if err := root.Parse(args); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	err := root.Run(context.Background())
	return stdout.String(), stderr.String(), err
}

func TestStoreKitNotificationsDecode(t *testing.T) {
	transaction := storeKitTestJWS(`{"transactionId":"2000000000000001","productId":"com.example.monthly"}`)
	renewal := storeKitTestJWS(`{"autoRenewProductId":"com.example.yearly"}`)
	notification := storeKitTestJWS(`{"notificationType":"DID_CHANGE_RENEWAL_PREF","subtype":"DOWNGRADE","notificationUUID":"uuid-1",` +
		`"data":{"environment":"Sandbox","bundleId":"com.example.app","signedTransactionInfo":"` + transaction + `","signedRenewalInfo":"` + renewal + `"}}`)
	body := `{"signedPayload":"` + notification + `"}`

	stdout, stderr, err := runStoreKitDecode(t, body, "storekit", "notifications", "decode", "--file", "-", "--no-verify", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v (stderr %q)", err, stderr)
	}
	if !strings.Contains(stderr, "not signature-verified") {
		t.Fatalf("stderr = %q, want unverified warning", stderr)
	}
	var result struct {
		Verified         bool   `json:"verified"`
		NotificationType string `json:"notificationType"`
		Subtype          string `json:"subtype"`
		Environment      string `json:"environment"`
		BundleID         string `json:"bundleId"`
		Transaction      struct {
			TransactionID string `json:"transactionId"`
		} `json:"transaction"`
		RenewalInfo struct {
			AutoRenewProductID string `json:"autoRenewProductId"`
		} `json:"renewalInfo"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON output %q: %v", stdout, err)
	}
	if result.Verified || result.NotificationType != "DID_CHANGE_RENEWAL_PREF" || result.Subtype != "DOWNGRADE" || result.Environment != "Sandbox" ||
		result.BundleID != "com.example.app" || result.Transaction.TransactionID != "2000000000000001" || result.RenewalInfo.AutoRenewProductID != "com.example.yearly" {
		t.Fatalf("result = %+v", result)
	}

	stdout, _, err = runStoreKitDecode(t, "", "storekit", "notifications", "decode", "--signed-payload", notification)
	if err == nil || !strings.Contains(err.Error(), "x5c") || stdout != "" {
		t.Fatalf("unsigned payload without --no-verify: err = %v, stdout = %q", err, stdout)
	}
}

func TestStoreKitNotificationsDecodeRequiresOneInput(t *testing.T) {
	assertUsageExitWithDeps(t, unexpectedStoreKitASCClient(t),
		[]string{"storekit", "notifications", "decode", "--signed-payload", "a.b.c", "--file", "-"},
		"exactly one of --signed-payload or --file is required")
}

func TestStoreKitNotificationsListenRequiresAllowRemoteForNonLoopback(t *testing.T) {
	assertUsageExitWithDeps(t, unexpectedStoreKitASCClient(t),
		[]string{"storekit", "notifications", "listen", "--host", "0.0.0.0", "--port", "0"},
		`binding to non-loopback host "0.0.0.0" requires --allow-remote`)
}

func TestStoreKitNotificationsListenRefusesUnverifiedExecOnRemoteHost(t *testing.T) {
	assertUsageExitWithDeps(t, unexpectedStoreKitASCClient(t),
		[]string{"storekit", "notifications", "listen", "--host", "0.0.0.0", "--port", "0", "--allow-remote", "--no-verify", "--exec", "true"},
		`--no-verify with --exec requires a loopback host, not "0.0.0.0"`)
}

func TestStoreKitNotificationsListenRejectsInvalidFilters(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown environment", []string{"--environment", "staging"}, "--environment must be one of: production, sandbox"},
		{"blank environment", []string{"--environment", " "}, "--environment must not be empty"},
		{"blank bundle id", []string{"--bundle-id", ""}, "--bundle-id must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertUsageExitWithDeps(t, unexpectedStoreKitASCClient(t),
				append([]string{"storekit", "notifications", "listen", "--port", "0"}, tt.args...),
				tt.want)
		})
	}
}
