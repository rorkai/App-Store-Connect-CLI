package web

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestBindWebSessionFlagsOmitsRemovedTwoFactorCodeAlias(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	flags := bindWebSessionFlags(fs)

	if fs.Lookup("two-factor-code") != nil {
		t.Fatal("removed --two-factor-code alias is still registered")
	}
	if flags.twoFactorCodeCommand == nil {
		t.Fatal("expected two-factor-code-command pointer to be populated")
	}
	if fs.Lookup("two-factor-code-command") == nil {
		t.Fatal("expected --two-factor-code-command to remain registered")
	}
	if fs.Lookup("provider-id") == nil {
		t.Fatal("expected --provider-id to be registered")
	}
	if fs.Lookup("public-provider-id") == nil {
		t.Fatal("expected --public-provider-id to be registered")
	}
}

func TestResolveWebSessionForCommandPassesTwoFactorCodeCommand(t *testing.T) {
	d, _, _ := newWebTestDeps()
	restoreResolve := SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode, twoFactorCodeCommand string) (*webcore.AuthSession, string, error) {
		if appleID != "user@example.com" {
			t.Fatalf("appleID = %q, want %q", appleID, "user@example.com")
		}
		if twoFactorCode != "" {
			t.Fatalf("twoFactorCode = %q, want empty", twoFactorCode)
		}
		if twoFactorCodeCommand != "osascript /tmp/get-apple-2fa-code.scpt" {
			t.Fatalf("twoFactorCodeCommand = %q, want osascript helper", twoFactorCodeCommand)
		}
		return &webcore.AuthSession{}, "test", nil
	})
	t.Cleanup(restoreResolve)

	flags := webSessionFlags{
		appleID:              ptrTo("user@example.com"),
		twoFactorCodeCommand: ptrTo("osascript /tmp/get-apple-2fa-code.scpt"),
	}

	session, _, cancel, err := resolveWebSessionForCommandWith(context.Background(), d, flags)
	defer cancel()
	if err != nil {
		t.Fatalf("resolveWebSessionForCommandWith() error = %v", err)
	}
	if session == nil {
		t.Fatal("expected session")
	}
}

func TestResolveWebSessionForCommandSelectsProvider(t *testing.T) {
	d, _, _ := newWebTestDeps()
	expected := &webcore.AuthSession{UserEmail: "user@example.com"}
	restoreResolve := SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode, twoFactorCodeCommand string) (*webcore.AuthSession, string, error) {
		return expected, "cache", nil
	})
	t.Cleanup(restoreResolve)

	origSelectProvider := selectWebProviderFn
	origPersist := persistWebSessionFn
	t.Cleanup(func() {
		selectWebProviderFn = origSelectProvider
		persistWebSessionFn = origPersist
	})

	selected := false
	selectWebProviderFn = func(ctx context.Context, session *webcore.AuthSession, selection webcore.ProviderSelection) error {
		selected = true
		if session != expected {
			t.Fatal("expected resolved session to be selected")
		}
		if selection.ProviderID != 123456 {
			t.Fatalf("ProviderID = %d, want 123456", selection.ProviderID)
		}
		if selection.PublicProviderID != "TEAM123" {
			t.Fatalf("PublicProviderID = %q, want TEAM123", selection.PublicProviderID)
		}
		session.ProviderID = selection.ProviderID
		session.PublicProviderID = selection.PublicProviderID
		return nil
	}
	persisted := false
	persistWebSessionFn = func(session *webcore.AuthSession) error {
		persisted = true
		if session != expected {
			t.Fatal("expected selected session to be persisted")
		}
		return nil
	}

	providerID := int64(123456)
	flags := webSessionFlags{
		appleID:              ptrTo("user@example.com"),
		twoFactorCodeCommand: ptrTo(""),
		providerID:           &providerID,
		publicProviderID:     ptrTo("TEAM123"),
	}

	session, _, cancel, err := resolveWebSessionForCommandWith(context.Background(), d, flags)
	defer cancel()
	if err != nil {
		t.Fatalf("resolveWebSessionForCommandWith() error = %v", err)
	}
	if session != expected {
		t.Fatal("expected selected session")
	}
	if !selected {
		t.Fatal("expected provider selection")
	}
	if !persisted {
		t.Fatal("expected selected provider session to be persisted")
	}
}

func TestResolveWebSessionForCommandDoesNotPersistBeforeProviderSelection(t *testing.T) {
	d, _, _ := newWebTestDeps()
	origTryResume := tryResumeSessionFn
	origTryResumeLast := tryResumeLastFn
	origLoadCachedSession := loadCachedSessionFn
	origLoadLastCachedSession := loadLastCachedSessionFn
	origWebLogin := webLoginFn
	origWebLoginWithClient := webLoginWithClientFn
	origSelectProvider := selectWebProviderFn
	origPersist := persistWebSessionFn
	t.Cleanup(func() {
		tryResumeSessionFn = origTryResume
		tryResumeLastFn = origTryResumeLast
		loadCachedSessionFn = origLoadCachedSession
		loadLastCachedSessionFn = origLoadLastCachedSession
		webLoginFn = origWebLogin
		webLoginWithClientFn = origWebLoginWithClient
		selectWebProviderFn = origSelectProvider
		persistWebSessionFn = origPersist
	})

	t.Setenv(webPasswordEnv, "secret")

	providerID := int64(123456)
	flags := webSessionFlags{
		appleID:              ptrTo("user@example.com"),
		twoFactorCodeCommand: ptrTo(""),
		providerID:           &providerID,
		publicProviderID:     ptrTo("TEAM123"),
	}

	selectErr := errors.New("provider unavailable")
	selectWebProviderFn = func(ctx context.Context, session *webcore.AuthSession, selection webcore.ProviderSelection) error {
		return selectErr
	}
	persistWebSessionFn = func(session *webcore.AuthSession) error {
		t.Fatal("did not expect session cache persistence before provider selection succeeds")
		return nil
	}

	t.Run("fresh login", func(t *testing.T) {
		tryResumeSessionFn = func(ctx context.Context, username string) (*webcore.AuthSession, bool, error) {
			return nil, false, nil
		}
		tryResumeLastFn = func(ctx context.Context) (*webcore.AuthSession, bool, error) {
			t.Fatal("did not expect last-session cache lookup when apple-id is provided")
			return nil, false, nil
		}
		webLoginFn = func(ctx context.Context, creds webcore.LoginCredentials) (*webcore.AuthSession, error) {
			if creds.Username != "user@example.com" {
				t.Fatalf("Username = %q, want user@example.com", creds.Username)
			}
			return &webcore.AuthSession{UserEmail: creds.Username}, nil
		}

		_, _, cancel, err := resolveWebSessionForCommandWith(context.Background(), d, flags)
		defer cancel()
		if !errors.Is(err, selectErr) {
			t.Fatalf("expected provider selection error, got %v", err)
		}
	})

	t.Run("auto reauth", func(t *testing.T) {
		cachedClient := &http.Client{}
		tryResumeSessionFn = func(ctx context.Context, username string) (*webcore.AuthSession, bool, error) {
			return nil, false, webcore.ErrCachedSessionExpired
		}
		tryResumeLastFn = func(ctx context.Context) (*webcore.AuthSession, bool, error) {
			t.Fatal("did not expect last-session cache lookup when apple-id is provided")
			return nil, false, nil
		}
		loadCachedSessionFn = func(username string) (*webcore.AuthSession, bool, error) {
			return &webcore.AuthSession{Client: cachedClient, UserEmail: username}, true, nil
		}
		loadLastCachedSessionFn = func() (*webcore.AuthSession, bool, error) {
			t.Fatal("did not expect last cached-session load when apple-id is provided")
			return nil, false, nil
		}
		webLoginWithClientFn = func(ctx context.Context, client *http.Client, creds webcore.LoginCredentials) (*webcore.AuthSession, error) {
			if client != cachedClient {
				t.Fatal("expected cached client to be reused")
			}
			return &webcore.AuthSession{Client: client, UserEmail: creds.Username}, nil
		}

		_, _, cancel, err := resolveWebSessionForCommandWith(context.Background(), d, flags)
		defer cancel()
		if !errors.Is(err, selectErr) {
			t.Fatalf("expected provider selection error, got %v", err)
		}
	})
}

func TestRefusedProviderSelectionKeepsTheSavedProvider(t *testing.T) {
	origSelectProvider, origPersist, origLoad := selectWebProviderFn, persistWebSessionFn, loadCachedSessionFn
	t.Cleanup(func() {
		selectWebProviderFn, persistWebSessionFn, loadCachedSessionFn = origSelectProvider, origPersist, origLoad
	})
	readOnlyRefusal := &webcore.ProviderSwitchRefusedError{Setting: "--read-only", RequestedProviderID: 42}

	for _, test := range []struct {
		name    string
		refusal error
		cached  *webcore.AuthSession
		want    string
	}{
		{name: "unknown provider on a first sign-in", refusal: webcore.ErrInvalidProviderSelection, want: "7/TEAM7"},
		{name: "unknown provider", refusal: webcore.ErrInvalidProviderSelection, cached: &webcore.AuthSession{ProviderID: 42, DeveloperTeamID: "TEAM42"}, want: "42/TEAM42"},
		{name: "read-only on a first sign-in", refusal: readOnlyRefusal, want: "7/TEAM7"},
		{name: "read-only", refusal: readOnlyRefusal, cached: &webcore.AuthSession{ProviderID: 42, DeveloperTeamID: "TEAM42"}, want: "42/TEAM42"},
	} {
		t.Run(test.name, func(t *testing.T) {
			selectWebProviderFn = func(context.Context, *webcore.AuthSession, webcore.ProviderSelection) error {
				return test.refusal
			}
			d, _, _ := newWebTestDeps()
			loadCachedSessionFn = func(string) (*webcore.AuthSession, bool, error) {
				return test.cached, test.cached != nil, nil
			}
			var saved []string
			persistWebSessionFn = func(session *webcore.AuthSession) error {
				saved = append(saved, fmt.Sprintf("%d/%s", session.ProviderID, session.DeveloperTeamID))
				return nil
			}
			session := &webcore.AuthSession{UserEmail: "user@example.com", ProviderID: 7, DeveloperTeamID: "TEAM7"}
			err := selectResolvedWebSessionProviderWith(context.Background(), d, session, webcore.ProviderSelection{ProviderID: 42})
			if !errors.Is(err, test.refusal) {
				t.Fatalf("err = %v, want the provider refusal", err)
			}
			if len(saved) != 1 || saved[0] != test.want {
				t.Fatalf("saved providers = %v, want [%s]", saved, test.want)
			}
		})
	}
}

func ptrTo(value string) *string {
	return &value
}

func TestWebCommandOperationSurvivesSlowInteractiveAuthentication(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "150ms")

	origResolveSession := resolveSessionFn
	origGetOverview := getAnalyticsOverviewFn
	t.Cleanup(func() {
		resolveSessionFn = origResolveSession
		getAnalyticsOverviewFn = origGetOverview
	})

	resolveSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		// Stands in for the password prompt, the 2FA prompt, or a configured
		// --two-factor-code-command, any of which can outlast the request budget.
		time.Sleep(300 * time.Millisecond)
		return &webcore.AuthSession{Client: &http.Client{}}, "fresh", nil
	}

	var operationCtxErr error
	getAnalyticsOverviewFn = func(ctx context.Context, client *webcore.Client, appID, startDate, endDate string) (*webcore.AnalyticsOverview, error) {
		operationCtxErr = ctx.Err()
		return &webcore.AnalyticsOverview{AppID: appID, StartDate: startDate, EndDate: endDate}, nil
	}

	d, _, _ := newWebTestDeps()
	cmd := newWebAnalyticsOverviewCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--apple-id", "user@example.com",
		"--app", "app-1",
		"--start", "2025-12-24",
		"--end", "2026-03-23",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	captureOutput(t, func() {
		var execErr error
		synctest.Test(t, func(*testing.T) { execErr = cmd.Exec(context.Background(), nil) })
		if execErr != nil {
			t.Fatalf("exec error: %v", execErr)
		}
	})

	if operationCtxErr != nil {
		t.Fatalf("operation context expired during authentication: %v", operationCtxErr)
	}
}

func TestResolveWebSessionForCommandStartsRequestBudgetAfterAuthentication(t *testing.T) {
	d, _, _ := newWebTestDeps()
	t.Setenv("ASC_TIMEOUT", "150ms")

	restoreResolve := SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode, twoFactorCodeCommand string) (*webcore.AuthSession, string, error) {
		if _, ok := ctx.Deadline(); ok {
			t.Error("expected session resolution to run without the request deadline")
		}
		time.Sleep(300 * time.Millisecond)
		return &webcore.AuthSession{}, "fresh", nil
	})
	t.Cleanup(restoreResolve)

	flags := webSessionFlags{
		appleID:              ptrTo("user@example.com"),
		twoFactorCodeCommand: ptrTo(""),
	}

	synctest.Test(t, func(t *testing.T) {
		session, requestCtx, cancel, err := resolveWebSessionForCommandWith(context.Background(), d, flags)
		defer cancel()
		if err != nil {
			t.Fatalf("resolveWebSessionForCommandWith() error = %v", err)
		}
		if session == nil {
			t.Fatal("expected session")
		}
		if err := requestCtx.Err(); err != nil {
			t.Fatalf("request context expired during authentication: %v", err)
		}
		deadline, ok := requestCtx.Deadline()
		if !ok {
			t.Fatal("expected the request context to be bounded")
		}
		if remaining := time.Until(deadline); remaining != 150*time.Millisecond {
			t.Fatalf("expected the full 150ms request budget, got %v", remaining)
		}
	})
}

func TestResolveWebSessionForCommandSelectsProviderOnRefreshedContext(t *testing.T) {
	d, _, _ := newWebTestDeps()
	t.Setenv("ASC_TIMEOUT", "150ms")

	expected := &webcore.AuthSession{UserEmail: "user@example.com"}
	restoreResolve := SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode, twoFactorCodeCommand string) (*webcore.AuthSession, string, error) {
		time.Sleep(300 * time.Millisecond)
		return expected, "fresh", nil
	})
	t.Cleanup(restoreResolve)

	origSelectProvider := selectWebProviderFn
	origPersist := persistWebSessionFn
	t.Cleanup(func() {
		selectWebProviderFn = origSelectProvider
		persistWebSessionFn = origPersist
	})

	var selectionCtxErr error
	selectWebProviderFn = func(ctx context.Context, session *webcore.AuthSession, selection webcore.ProviderSelection) error {
		selectionCtxErr = ctx.Err()
		return nil
	}
	persistWebSessionFn = func(session *webcore.AuthSession) error { return nil }

	providerID := int64(123456)
	flags := webSessionFlags{
		appleID:              ptrTo("user@example.com"),
		twoFactorCodeCommand: ptrTo(""),
		providerID:           &providerID,
	}

	var err error
	synctest.Test(t, func(*testing.T) {
		var cancel context.CancelFunc
		_, _, cancel, err = resolveWebSessionForCommandWith(context.Background(), d, flags)
		cancel()
	})
	if err != nil {
		t.Fatalf("resolveWebSessionForCommandWith() error = %v", err)
	}
	if selectionCtxErr != nil {
		t.Fatalf("provider selection ran on an expired context: %v", selectionCtxErr)
	}
}

func TestResolveWebSessionForCommandRequestContextFollowsParentCancellation(t *testing.T) {
	d, _, _ := newWebTestDeps()
	restoreResolve := SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode, twoFactorCodeCommand string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{}, "cache", nil
	})
	t.Cleanup(restoreResolve)

	parent, cancelParent := context.WithCancel(context.Background())
	flags := webSessionFlags{
		appleID:              ptrTo("user@example.com"),
		twoFactorCodeCommand: ptrTo(""),
	}

	_, requestCtx, cancel, err := resolveWebSessionForCommandWith(parent, d, flags)
	defer cancel()
	if err != nil {
		t.Fatalf("resolveWebSessionForCommandWith() error = %v", err)
	}

	cancelParent()
	select {
	case <-requestCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("expected parent cancellation to cancel the request context")
	}
	if !errors.Is(requestCtx.Err(), context.Canceled) {
		t.Fatalf("request context error = %v, want context.Canceled", requestCtx.Err())
	}
}

func TestWithWebAuthHintCoversSessionInfoAuthStatus(t *testing.T) {
	t.Setenv("ASC_WEB_SESSION_SOURCE", "")
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		session := &webcore.AuthSession{Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: http.NoBody, Header: http.Header{}}, nil
		})}}
		err := webcore.SelectProvider(context.Background(), session, webcore.ProviderSelection{ProviderID: 123456})
		if err == nil {
			t.Fatalf("SelectProvider() error = nil, want session info status %d", status)
		}
		reported := withWebAuthHint(err, "web apps list")
		if got := reported.Error(); !strings.Contains(got, "run 'asc web auth login'") {
			t.Fatalf("withWebAuthHint() = %q, want the web auth login hint for status %d", got, status)
		}
		if hint := shared.JSONRecoveryHint(reported); !strings.Contains(hint, "asc web auth login") || strings.Contains(hint, "123456") {
			t.Fatalf("expected safe sign-in guidance for %d, got %q", status, hint)
		}

	}
}

func TestWithWebAuthHintForbiddenGuidance(t *testing.T) {
	const roleHint = "Run asc web auth status and verify the selected Apple account has access to the requested action."
	tests := []struct {
		name          string
		body          string
		wantHint      string
		wantInMessage bool
	}{
		{
			name:          "required agreement",
			body:          `{"errors":[{"status":"403","code":"FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED","title":"A required agreement is missing or has expired","detail":"This request requires an in-effect agreement that has not been signed or has expired."}]}`,
			wantHint:      asc.RequiredAgreementRemediation("FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED"),
			wantInMessage: true,
		},
		{
			name:     "role",
			body:     `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Access denied","detail":"no access"}]}`,
			wantHint: roleHint,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session := &webcore.AuthSession{Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(test.body)), Header: http.Header{}}, nil
			})}}
			_, err := webcore.NewClient(session).GetAppAvailability(context.Background(), "app-1")
			if err == nil {
				t.Fatal("GetAppAvailability() error = nil, want 403")
			}
			reported := withWebAuthHint(err, "web apps availability view")
			if hint := shared.JSONRecoveryHint(reported); hint != test.wantHint {
				t.Fatalf("JSON hint = %q, want %q", hint, test.wantHint)
			}
			if strings.Contains(reported.Error(), test.wantHint) != test.wantInMessage {
				t.Fatalf("withWebAuthHint() = %q, want hint in message = %v", reported.Error(), test.wantInMessage)
			}
			if !test.wantInMessage {
				return
			}
			for name, roleReported := range map[string]error{
				"withWebAccountHolderHint":   withWebAccountHolderHint(err, "web subscriptions availability remove-from-sale"),
				"withNextBuildNumberSetHint": withNextBuildNumberSetHint(err),
			} {
				if hint := shared.JSONRecoveryHint(roleReported); hint != test.wantHint || !strings.Contains(roleReported.Error(), test.wantHint) {
					t.Fatalf("%s() = %q (JSON hint %q), want the agreement remediation", name, roleReported.Error(), hint)
				}
			}
		})
	}
}

func TestWithWebAuthHintDoesNotRepeatDeveloperPortalSessionGuidance(t *testing.T) {
	// Apple redirects an expired session to its sign-in page.
	for status, wantStatus := range map[int]int{
		http.StatusUnauthorized: http.StatusUnauthorized,
		http.StatusForbidden:    http.StatusForbidden,
		http.StatusFound:        http.StatusUnauthorized,
	} {
		session := &webcore.AuthSession{Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: http.NoBody, Header: http.Header{"Location": {"https://idmsa.apple.com/signin"}}}, nil
		})}}
		_, err := webcore.NewClient(session).AssignDeveloperAppGroup(context.Background(), webcore.DeveloperAppGroupAssignRequest{BundleID: "bundle-1", GroupID: "GROUP1"})
		if err == nil {
			t.Fatalf("AssignDeveloperAppGroup() error = nil, want Developer Portal status %d", status)
		}
		got := withWebAuthHint(err, "web app-groups assign")
		if want := "web app-groups assign failed: " + err.Error(); got.Error() != want {
			t.Fatalf("withWebAuthHint() = %q, want %q", got, want)
		}
		if apiErr, ok := errors.AsType[*webcore.APIError](got); !ok || apiErr.Status != wantStatus {
			t.Fatalf("answer %d: withWebAuthHint() = %v, want API status %d", status, got, wantStatus)
		}
		if hint := shared.JSONRecoveryHint(got); !strings.Contains(hint, "asc web auth status") {
			t.Fatalf("answer %d: JSON hint = %q, want the web session check", status, hint)
		}
	}
}

// TestResolveWebSessionForCommandRefusesProviderSwitchWhenWritesAreOff covers
// how a command passes its no-write setting to provider selection and renders
// the refusal: read-only exits like every read-only refusal, --dry-run as a
// usage error, and both keep the session cached on its own provider.
func TestResolveWebSessionForCommandRefusesProviderSwitchWhenWritesAreOff(t *testing.T) {
	const (
		readOnlyHint = "The session stays on provider 111 / TEAM111 / Old Team. To switch, run 'asc web auth login --provider-id 222' with neither --read-only nor ASC_READ_ONLY set; later commands then run on provider 222."
		dryRunHint   = "The session stays on provider 111 / TEAM111 / Old Team. To switch, run 'asc web auth login --provider-id 222' first (or run this command without --dry-run); a dry run on that provider then needs no switch."
	)
	tests := []struct {
		name         string
		readOnlyFlag bool
		readOnlyEnv  string
		dryRun       bool
		wantSetting  string
		wantHint     string
	}{
		{name: "writes allowed", wantSetting: ""},
		{name: "read-only flag", readOnlyFlag: true, wantSetting: "--read-only", wantHint: readOnlyHint},
		{name: "ASC_READ_ONLY", readOnlyEnv: "1", wantSetting: "ASC_READ_ONLY", wantHint: readOnlyHint},
		{name: "dry-run", dryRun: true, wantSetting: "--dry-run", wantHint: dryRunHint},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(readonly.EnvVar, test.readOnlyEnv)
			readonly.SetFlagEnabled(test.readOnlyFlag)
			t.Cleanup(func() { readonly.SetFlagEnabled(false) })

			d, _, stderr := newWebTestDeps()
			expected := &webcore.AuthSession{UserEmail: "user@example.com", ProviderID: 111}
			restoreResolve := SetResolveWebSession(func(ctx context.Context, appleID, password, twoFactorCode, twoFactorCodeCommand string) (*webcore.AuthSession, string, error) {
				return expected, "cache", nil
			})
			t.Cleanup(restoreResolve)
			origSelectProvider := selectWebProviderFn
			origPersist := persistWebSessionFn
			t.Cleanup(func() {
				selectWebProviderFn = origSelectProvider
				persistWebSessionFn = origPersist
			})
			selectWebProviderFn = func(ctx context.Context, session *webcore.AuthSession, selection webcore.ProviderSelection) error {
				if selection.RefuseSwitchUnder != test.wantSetting {
					t.Fatalf("RefuseSwitchUnder = %q, want %q", selection.RefuseSwitchUnder, test.wantSetting)
				}
				if selection.RefuseSwitchUnder != "" {
					return &webcore.ProviderSwitchRefusedError{
						Setting:             selection.RefuseSwitchUnder,
						CurrentProvider:     "111 / TEAM111 / Old Team",
						RequestedProvider:   "222 / TEAM222 / New Team",
						RequestedProviderID: 222,
					}
				}
				session.ProviderID = selection.ProviderID
				return nil
			}
			persisted := false
			persistWebSessionFn = func(session *webcore.AuthSession) error {
				persisted = true
				if test.wantSetting != "" && session.ProviderID != 111 {
					t.Fatalf("refused switch cached the session on provider %d, want 111", session.ProviderID)
				}
				return nil
			}

			fs := flag.NewFlagSet("web apps delete", flag.ContinueOnError)
			dryRun := fs.Bool("dry-run", false, "")
			flags := bindWebSessionFlags(fs)
			*dryRun = test.dryRun
			*flags.appleID = "user@example.com"
			*flags.providerID = 222

			_, _, cancel, err := resolveWebSessionForCommandWith(context.Background(), d, flags)
			defer cancel()

			if test.wantSetting == "" {
				if err != nil || !persisted {
					t.Fatalf("expected the switch to run and be cached, err = %v, persisted = %t", err, persisted)
				}
				return
			}
			if !persisted {
				t.Fatal("refused switch dropped the session instead of caching it on its own provider")
			}
			wantMessage := test.wantSetting + " is set; refusing to switch the web session from provider 111 / TEAM111 / Old Team to provider 222 / TEAM222 / New Team"
			if test.dryRun {
				if !shared.IsReportedUsageError(err) || errors.Is(err, readonly.ErrRefused) {
					t.Fatalf("expected a reported usage error that is not a read-only refusal, got %#v", err)
				}
				if want := "Error: " + wantMessage + "\nHint: " + test.wantHint + "\n"; stderr.String() != want {
					t.Fatalf("stderr = %q, want %q", stderr.String(), want)
				}
				return
			}
			if !errors.Is(err, readonly.ErrRefused) || err.Error() != wantMessage {
				t.Fatalf("expected read-only refusal %q, got %v", wantMessage, err)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok || hinted.Hint != test.wantHint {
				t.Fatalf("expected hint %q, got %#v", test.wantHint, err)
			}
		})
	}
}
