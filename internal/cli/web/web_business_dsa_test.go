package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebBusinessDSAStatus(t *testing.T) {
	t.Setenv("ASC_WEB_MIN_REQUEST_INTERVAL", "0")
	originalResolve := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = originalResolve })

	const accountID = "abcde123-45ab-4cde-8fab-0123456789ab"
	response := `{"accountId":"` + strings.ToUpper(accountID) + `","traderDeclaration":"TRADER","sellerInfo":[{"id":"private-seller","verificationStatus":"VERIFIED","isEuCovered":false,"verificationStatusLocKey":"private-key","email":"private-contact@example.com","address":{"line":"private-address"}}]}`
	var responseBody string
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		if req.Method != http.MethodGet || req.Host != "appstoreconnect.apple.com" || req.URL.Path != "/v1/accounts/"+accountID+"/sellerInfo" || req.URL.RawQuery != "" {
			t.Errorf("request = %s %s", req.Method, req.URL)
		}
		_, _ = io.WriteString(w, responseBody)
	}))
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := customAppUsersRewriteTransport{target: target, base: server.Client().Transport}
	var sessionResolutions int
	resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		sessionResolutions++
		return &webcore.AuthSession{PublicProviderID: accountID, Client: &http.Client{Transport: transport}}, "fixture", nil
	}

	for _, tc := range []struct {
		name, body, output, want, diagnostic, requestError string
		extra                                              []string
	}{
		{name: "sanitized JSON", body: response, output: "json", want: `{"traderDeclaration":"TRADER","sellerInfo":[{"verificationStatus":"VERIFIED","isEuCovered":false}]}`},
		{name: "table", body: response, output: "table", want: "VERIFIED"},
		{name: "malformed response", body: `{"traderDeclaration":"private-contact@example.com",`, output: "json", requestError: "DSA status returned a malformed response"},
		{name: "different account", body: strings.Replace(response, strings.ToUpper(accountID), "private-other-account", 1), output: "json", requestError: "DSA status response identifies another account"},
		{name: "missing declaration", body: `{"accountId":"private-account"}`, output: "json", requestError: "DSA status response is missing traderDeclaration"},
		{name: "invalid output before auth", output: "csv", diagnostic: "--output"},
		{name: "unexpected arguments before auth", output: "json", extra: []string{"stray"}, diagnostic: "unexpected positional arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			responseBody = tc.body
			beforeRequests, beforeSessions := requests, sessionResolutions
			d, stdout, stderr := newWebTestDeps()
			args := []string{"business", "dsa", "status", "--output", tc.output}
			err := NewWebCommand(d).ParseAndRun(context.Background(), append(args, tc.extra...))
			if tc.diagnostic != "" {
				if shared.ClassifyUsageError(err) == "" || !strings.Contains(stderr.String(), tc.diagnostic) || stdout.Len() != 0 || requests != beforeRequests || sessionResolutions != beforeSessions {
					t.Fatalf("error = %v, stderr = %q, stdout = %q, requests = %d, sessions = %d", err, stderr, stdout, requests-beforeRequests, sessionResolutions-beforeSessions)
				}
				return
			}
			if requests != beforeRequests+1 || sessionResolutions != beforeSessions+1 {
				t.Fatalf("requests = %d, sessions = %d", requests-beforeRequests, sessionResolutions-beforeSessions)
			}
			if tc.requestError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.requestError) || strings.Contains(err.Error(), "private-") || strings.Contains(strings.ToLower(err.Error()), accountID) || stdout.Len() != 0 {
					t.Fatalf("error = %v, stdout = %q", err, stdout)
				}
				return
			}
			got := strings.TrimSpace(stdout.String())
			if err != nil || stderr.Len() != 0 || strings.Contains(got, "private-") {
				t.Fatalf("error = %v, stderr = %q, stdout = %q", err, stderr, stdout)
			}
			if tc.output == "json" && got != tc.want || tc.output == "table" && (!strings.Contains(got, tc.want) || !strings.Contains(got, "TRADER") || !strings.Contains(got, "false")) {
				t.Fatalf("stdout = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWebBrokerForbiddenExplainsLentSession(t *testing.T) {
	t.Setenv("ASC_WEB_MIN_REQUEST_INTERVAL", "0")
	originalResolve := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = originalResolve })

	const accountID = "abcde123-45ab-4cde-8fab-0123456789ab"
	resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			ProviderID:       123,
			PublicProviderID: accountID,
			Client: &http.Client{
				Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					return nil, &webcore.BrokerError{
						Status:  http.StatusForbidden,
						Code:    "private-code",
						Message: "private-contact",
					}
				}),
			},
		}, "broker", nil
	}
	privacyFile := filepath.Join(t.TempDir(), "privacy.json")
	if err := os.WriteFile(privacyFile, []byte(`{"schemaVersion":1,"dataUsages":[{"category":"EMAIL_ADDRESS","purposes":["APP_FUNCTIONALITY"],"dataProtections":["DATA_LINKED_TO_YOU"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, problem, hint string
		args                []string
		redactsBroker       bool
	}{
		{name: "dsa status", redactsBroker: true, problem: "DSA status can't be read through the lent web session", hint: "https://appstoreconnect.apple.com/business", args: []string{"business", "dsa", "status"}},
		{name: "privacy apply", problem: "the lent web session can't send this request", hint: "do not retry or sign in again", args: []string{"privacy", "apply", "--app", "123456789", "--file", privacyFile}},
		{name: "sign-in-keys view", problem: "the lent web session can't send this request", hint: "do not retry or sign in again", args: []string{"sign-in-keys", "view", "--key-id", "ABC123DEF4"}},
		{name: "app-groups list", problem: "the lent web session can't send this request", hint: "do not retry or sign in again", args: []string{"app-groups", "list"}},
		{name: "auth capabilities", problem: "the lent web session can't send this request", hint: "do not retry or sign in again", args: []string{"auth", "capabilities", "--key-id", "ABC123DEF4"}},
		{name: "finance transaction-tax download", problem: "the lent web session can't send this request", hint: "do not retry or sign in again", args: []string{"finance", "transaction-tax", "download", "--date", "2026-11", "--output-path", filepath.Join(t.TempDir(), "tax.zip")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, stdout, _ := newWebTestDeps()
			err := NewWebCommand(d).ParseAndRun(context.Background(), append(tc.args, "--output", "json"))
			if err == nil {
				t.Fatal("expected broker 403 error, got nil")
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
			if tc.redactsBroker && strings.Contains(err.Error(), "private-") || strings.Contains(strings.ToLower(err.Error()), accountID) {
				t.Fatalf("error exposed private values: %v", err)
			}
			if !strings.Contains(err.Error(), tc.problem) {
				t.Fatalf("error = %v, want %q", err, tc.problem)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok || !strings.Contains(hinted.Hint, tc.hint) {
				t.Fatalf("hint = %+v, want %q", hinted, tc.hint)
			}
			if got := shared.JSONRecoveryHint(err); got != hinted.Hint {
				t.Fatalf("JSONRecoveryHint = %q, want %q", got, hinted.Hint)
			}
			if diag, ok := shared.DiagnosticFromError(err); !ok || diag.Code != shared.DiagnosticDependencyFailed {
				t.Fatalf("diagnostic = (%+v, %v), want %q", diag, ok, shared.DiagnosticDependencyFailed)
			}
		})
	}
}
