package cmd

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	webcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestRunTypesEveryWebBrokerRefusal(t *testing.T) {
	refusal := &webcore.BrokerError{Status: http.StatusForbidden, Code: "private-code", Message: "private-contact"}
	refusingSession := &webcore.AuthSession{
		ProviderID:       123,
		PublicProviderID: "provider-public",
		Client: &http.Client{Transport: metadataUsageRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, refusal
		})},
	}
	for _, test := range []struct {
		name    string
		session *webcore.AuthSession
		args    []string
	}{
		{name: "session open", args: []string{"web", "apps", "history", "--app", "123456789"}},
		{name: "sign-in-keys view", session: refusingSession, args: []string{"web", "sign-in-keys", "view", "--key-id", "ABC123DEF4"}},
		{name: "app-groups list", session: refusingSession, args: []string{"web", "app-groups", "list"}},
		{name: "auth capabilities", session: refusingSession, args: []string{"web", "auth", "capabilities", "--key-id", "ABC123DEF4"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_WEB_MIN_REQUEST_INTERVAL", "0")
			t.Cleanup(webcmd.SetResolveWebSession(func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
				if test.session == nil {
					return nil, "", refusal
				}
				return test.session, "broker", nil
			}))
			runJSONErrorEnvelope(t, nil, test.args, ExitAuth, "dependency_failed", http.StatusForbidden, false, []string{"do not retry or sign in again"}, []string{"private-"})
		})
	}
}
