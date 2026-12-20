package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
)

const consoleTestCookie = "issued-session"

// consoleSignInServer answers Apple's sign-in, 2FA and the CloudKit Console
// session check with setupStatus. It fails the test if App Store Connect's
// session endpoint is asked.
func consoleSignInServer(t *testing.T, setupStatus int, setups *int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/appleauth/auth/signin/init":
			_, _ = w.Write(signinInitFixtureBody(t))
		case "/appleauth/auth/signin/complete":
			w.Header().Add("Set-Cookie", "myacinfo="+consoleTestCookie+"; Domain=apple.com; Path=/; Secure; HttpOnly")
			w.WriteHeader(http.StatusOK)
		case "/appleauth/auth/verify/trusteddevice/securitycode", "/appleauth/auth/2sv/trust":
			w.WriteHeader(http.StatusNoContent)
		case "/users/current/setup":
			*setups++
			if cookies := r.Cookies(); len(cookies) != 1 || cookies[0].Name != "myacinfo" || cookies[0].Value != consoleTestCookie {
				t.Errorf("session check sent cookies %v, want only the Apple sign-in cookie", cookies)
			}
			w.Header().Add("Set-Cookie", "X-APPLE-WEBAUTH-PCS-Cloudkit=pcs; Domain=.icloud.apple.com; Path=/")
			w.WriteHeader(setupStatus)
		case "/olympus/v1/session":
			t.Errorf("asked App Store Connect for the session under the CloudKit Console check")
			w.WriteHeader(http.StatusUnauthorized)
		default:
			serveSigninFixture(t, w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func newConsoleTestClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := newTestServerRoutedClient(t, server)
	client.Jar = jar
	return client
}

func TestCloudKitConsoleSignInChecksTheConsole(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		wantErr error
	}{
		{"accepted", http.StatusNoContent, nil},
		{"rejected", 421, ErrCloudKitConsoleSessionRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var setups int
			client := newConsoleTestClient(t, consoleSignInServer(t, tc.status, &setups))
			ctx := WithCloudKitConsoleSessionCheck(context.Background())
			session, err := LoginWithClient(ctx, client, LoginCredentials{Username: staleCookieTestAppleID, Password: staleCookieTestPassword})
			if !errors.Is(err, tc.wantErr) || setups != 1 {
				t.Fatalf("err = %v, session checks = %d; want %v after one check", err, setups, tc.wantErr)
			}
			if tc.wantErr != nil {
				return
			}
			if session.UserEmail != staleCookieTestAppleID || session.ProviderID != 0 {
				t.Fatalf("session = %q on provider %d, want the account with no provider", session.UserEmail, session.ProviderID)
			}
			for _, cookie := range client.Jar.Cookies(&url.URL{Scheme: "https", Host: "api.icloud.apple.com", Path: "/"}) {
				if cookie.Name != "myacinfo" {
					t.Fatalf("kept the Console's %s cookie", cookie.Name)
				}
			}
		})
	}
}

func TestCloudKitConsoleTwoFactorChecksTheConsole(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		rejected   bool
		wantStatus int
	}{
		{"accepted", http.StatusNoContent, false, 0},
		{"rejected", 421, true, http.StatusUnauthorized},
		{"server error", http.StatusServiceUnavailable, false, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var setups int
			server := consoleSignInServer(t, tc.status, &setups)
			client := newConsoleTestClient(t, server)
			client.Jar.SetCookies(&url.URL{Scheme: "https", Host: "idmsa.apple.com", Path: "/"}, []*http.Cookie{{Name: "myacinfo", Value: consoleTestCookie, Domain: "apple.com", Path: "/"}})
			session := &AuthSession{
				Client:           client,
				ServiceKey:       "service-key",
				AppleIDSessionID: "session-id",
				SCNT:             "scnt-token",
				twoFactorMethod:  twoFactorMethodTrustedDevice,
			}
			err := SubmitTwoFactorCode(WithCloudKitConsoleSessionCheck(context.Background()), session, "123456")
			var finalizeErr *TwoFactorFinalizationError
			wantErr := tc.wantStatus != 0
			if setups != 1 || errors.As(err, &finalizeErr) != wantErr || errors.Is(err, ErrCloudKitConsoleSessionRejected) != tc.rejected || (!wantErr && err != nil) {
				t.Fatalf("err = %v after %d session checks, want err=%v rejected=%v", err, setups, wantErr, tc.rejected)
			}
			if wantErr && finalizeErr.Status != tc.wantStatus {
				t.Fatalf("TwoFactorFinalizationError.Status = %d, want %d", finalizeErr.Status, tc.wantStatus)
			}
		})
	}
}

func TestProbeCloudKitConsoleSessionStatuses(t *testing.T) {
	for _, tc := range []struct {
		status         int
		rejected       bool
		ok             bool
		wantHTTPStatus int
	}{
		{http.StatusNoContent, false, true, 0},
		{http.StatusUnauthorized, true, false, 0},
		{421, true, false, 0},
		{http.StatusFound, true, false, 0},
		{http.StatusInternalServerError, false, false, http.StatusInternalServerError},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var followed bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/users/current/setup" {
					followed = true
					return
				}
				if tc.status == http.StatusFound {
					w.Header().Set("Location", "https://idmsa.apple.com/IDMSWebAuth/signin")
				}
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(server.Close)
			client := newConsoleTestClient(t, server)
			client.Jar.SetCookies(&url.URL{Scheme: "https", Host: "idmsa.apple.com", Path: "/"}, []*http.Cookie{{Name: "myacinfo", Value: consoleTestCookie, Domain: "apple.com", Path: "/"}})
			err := ProbeCloudKitConsoleSession(context.Background(), client)
			if (err == nil) != tc.ok || errors.Is(err, ErrCloudKitConsoleSessionRejected) != tc.rejected || followed {
				t.Fatalf("err = %v, followed redirect = %v; want ok=%v rejected=%v", err, followed, tc.ok, tc.rejected)
			}
			if tc.wantHTTPStatus != 0 {
				var statusErr *signinStatusError
				if !errors.As(err, &statusErr) || statusErr.HTTPStatusCode() != tc.wantHTTPStatus {
					t.Fatalf("err = %v, want *signinStatusError with status %d", err, tc.wantHTTPStatus)
				}
			}
		})
	}
}
