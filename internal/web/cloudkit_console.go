package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	// cloudKitConsoleDashboardURL redirects to Apple's IDMSWebAuth sign-in
	// page, which carries the Console's public sign-in widget configuration.
	cloudKitConsoleDashboardURL = "https://icloud.developer.apple.com/dashboard/"
	cloudKitConsoleOrigin       = "https://icloud.developer.apple.com"
	// CloudKitConsoleAPIBaseURL is the host the CloudKit Console calls with
	// its cookies.
	CloudKitConsoleAPIBaseURL = "https://api.icloud.apple.com"

	cloudKitConsoleSessionFilePrefix = "cloudkit-console-"
	cloudKitConsoleMaxPage           = 4 << 20
	cloudKitConsoleMaxRedirects      = 10
)

// ErrCloudKitConsoleSessionMissing reports that no CloudKit Console session
// is cached for the Apple Account.
var ErrCloudKitConsoleSessionMissing = errors.New("no CloudKit Console session")

// ErrCloudKitConsoleSessionRejected reports a cached CloudKit Console session
// Apple no longer accepts.
var ErrCloudKitConsoleSessionRejected = errors.New("CloudKit Console session expired")

var (
	cloudKitConsoleDashboard = cloudKitConsoleDashboardURL
	cloudKitConsoleAPIBase   = CloudKitConsoleAPIBaseURL
)

func cloudKitConsoleCookieURLs() []*url.URL {
	return []*url.URL{
		{Scheme: "https", Host: "idmsa.apple.com", Path: "/"},
		{Scheme: "https", Host: "icloud.developer.apple.com", Path: "/"},
		{Scheme: "https", Host: "api.icloud.apple.com", Path: "/"},
	}
}

// cloudKitConsoleSignInPage is the IDMSWebAuth page the Console redirects to:
// the widget key its sign-in uses, and the callback form the page submits
// once the widget reports success.
type cloudKitConsoleSignInPage struct {
	ServiceKey  string
	FrameID     string
	DomainID    string
	CallbackURL string
	Callback    url.Values
}

var (
	bootArgsPattern     = regexp.MustCompile(`(?s)<script[^>]*id="embed_login_boot_args"[^>]*>(.*?)</script>`)
	callbackFormPattern = regexp.MustCompile(`(?s)<form[^>]*id="callBackForm"[^>]*action="([^"]*)"[^>]*>(.*?)</form>`)
	hiddenInputPattern  = regexp.MustCompile(`(?s)<input\s[^>]*>`)
	inputAttrPattern    = regexp.MustCompile(`(?s)(name|value)\s*=\s*"([^"]*)"`)
)

func parseCloudKitConsoleSignInPage(pageURL *url.URL, body []byte) (*cloudKitConsoleSignInPage, error) {
	boot := bootArgsPattern.FindSubmatch(body)
	if boot == nil {
		return nil, errors.New("CloudKit Console sign-in page has no widget configuration")
	}
	var args struct {
		Direct struct {
			IFrameID         string `json:"iframeId"`
			EnableTiburonInd bool   `json:"enableTiburonInd"`
			AuthWidgetConfig struct {
				WidgetKey string `json:"widgetKey"`
			} `json:"authWidgetConfig"`
			App struct {
				AppIDKey         string `json:"appIdKey"`
				ReturnURLVersion string `json:"returnUrlVersion"`
			} `json:"app"`
		} `json:"direct"`
	}
	if err := json.Unmarshal(boot[1], &args); err != nil {
		return nil, fmt.Errorf("decode CloudKit Console sign-in configuration: %w", err)
	}
	page := &cloudKitConsoleSignInPage{
		ServiceKey: strings.TrimSpace(args.Direct.AuthWidgetConfig.WidgetKey),
		FrameID:    strings.TrimSpace(args.Direct.IFrameID),
		DomainID:   strings.TrimSpace(args.Direct.App.ReturnURLVersion),
		Callback:   url.Values{},
	}
	// The page's widget signs in with the app's own key when Apple marks it
	// as a first-party OAuth app.
	if args.Direct.EnableTiburonInd && strings.TrimSpace(args.Direct.App.AppIDKey) != "" {
		page.ServiceKey = strings.TrimSpace(args.Direct.App.AppIDKey)
	}
	if page.ServiceKey == "" {
		return nil, errors.New("CloudKit Console sign-in page has no widget key")
	}
	form := callbackFormPattern.FindSubmatch(body)
	if form == nil {
		return nil, errors.New("CloudKit Console sign-in page has no callback form")
	}
	action, err := url.Parse(html.UnescapeString(string(form[1])))
	if err != nil {
		return nil, fmt.Errorf("parse CloudKit Console callback URL: %w", err)
	}
	callback := pageURL.ResolveReference(action)
	if callback.Scheme != "https" || !strings.EqualFold(callback.Hostname(), pageURL.Hostname()) {
		return nil, errors.New("CloudKit Console callback form leaves the sign-in host")
	}
	page.CallbackURL = callback.String()
	for _, input := range hiddenInputPattern.FindAll(form[2], -1) {
		name, value := "", ""
		for _, attr := range inputAttrPattern.FindAllSubmatch(input, -1) {
			switch string(attr[1]) {
			case "name":
				name = html.UnescapeString(string(attr[2]))
			case "value":
				value = html.UnescapeString(string(attr[2]))
			}
		}
		if name != "" {
			page.Callback.Set(name, value)
		}
	}
	// The page fills in the frame ID before submitting the form.
	if page.Callback.Get("iframeId") == "" && page.FrameID != "" {
		page.Callback.Set("iframeId", page.FrameID)
	}
	return page, nil
}

// signInHeaders are the headers Apple's sign-in widget sends for a
// first-party OAuth app such as the CloudKit Console.
func (p *cloudKitConsoleSignInPage) signInHeaders() http.Header {
	headers := make(http.Header)
	headers.Set("X-Apple-OAuth-Client-Id", p.ServiceKey)
	headers.Set("X-Apple-OAuth-Client-Type", "firstPartyAuth")
	headers.Set("X-Apple-OAuth-Redirect-URI", "https://idmsa.apple.com")
	headers.Set("X-Apple-OAuth-Response-Mode", "web_message")
	headers.Set("X-Apple-OAuth-Response-Type", "code")
	if p.FrameID != "" {
		headers.Set("X-Apple-OAuth-State", p.FrameID)
		headers.Set("X-Apple-Frame-Id", p.FrameID)
	}
	if p.DomainID != "" {
		headers.Set("X-Apple-Domain-Id", p.DomainID)
	}
	return headers
}

type signInHeadersKey struct{}

type signInCompletionKey struct{}

// signInCompletion keeps what a first-party OAuth sign-in completion returned
// that the sign-in page's callback form may need.
type signInCompletion struct {
	grantCode string
}

func withSignInCompletion(ctx context.Context, completion *signInCompletion) context.Context {
	return context.WithValue(ctx, signInCompletionKey{}, completion)
}

// recordSignInCompletion keeps the grant code of a first-party OAuth sign-in
// completion, and with --api-debug logs the names (never the values) of the
// body fields and headers Apple returned.
func recordSignInCompletion(ctx context.Context, resp *http.Response, body []byte) {
	completion, _ := ctx.Value(signInCompletionKey{}).(*signInCompletion)
	if completion == nil {
		return
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(body, &fields)
	for _, key := range []string{"grantCode", "grant_code", "code"} {
		var code string
		if json.Unmarshal(fields[key], &code) == nil && strings.TrimSpace(code) != "" {
			completion.grantCode = strings.TrimSpace(code)
			break
		}
	}
	if webDebugEnabledFn() {
		keys := make([]string, 0, len(fields))
		for key := range fields {
			keys = append(keys, sanitizeWebAuthDiagnosticValue(key))
		}
		headers := make([]string, 0, len(resp.Header))
		for key := range resp.Header {
			headers = append(headers, sanitizeWebAuthDiagnosticValue(key))
		}
		slices.Sort(keys)
		slices.Sort(headers)
		webDebugLogger.Info("web auth signin completion", "status", resp.StatusCode, "body_fields", strings.Join(keys, ","), "headers", strings.Join(headers, ","), "grant_code", completion.grantCode != "")
	}
}

func withSignInHeaders(ctx context.Context, headers http.Header) context.Context {
	if len(headers) == 0 {
		return ctx
	}
	return context.WithValue(ctx, signInHeadersKey{}, headers)
}

func applySignInHeaders(ctx context.Context, req *http.Request) {
	headers, _ := ctx.Value(signInHeadersKey{}).(http.Header)
	for key, values := range headers {
		req.Header[key] = append([]string(nil), values...)
	}
}

// LoginCloudKitConsole signs in to the CloudKit Console with Apple Account
// credentials. It reuses the trust cookies of the account's cached web
// sessions, so Apple can skip 2FA. When 2FA is required it returns a partial
// session and an error wrapping *TwoFactorRequiredError: continue with
// SubmitTwoFactorCode, then FinishCloudKitConsoleSignIn.
func LoginCloudKitConsole(ctx context.Context, creds LoginCredentials) (*AuthSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	username := strings.TrimSpace(creds.Username)
	if username == "" {
		return nil, fmt.Errorf("apple id is required")
	}
	if strings.TrimSpace(creds.Password) == "" {
		return nil, fmt.Errorf("password is required")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create cookie jar: %w", err)
	}
	for _, trusted := range cachedTrustCookies(username) {
		hydrateCookieJar(jar, trusted)
	}
	client := newWebHTTPClient(newSessionCookieTrackingJar(jar), http.DefaultTransport)
	session := &AuthSession{Client: client, UserEmail: username, skipSessionInfo: true}

	page, err := openCloudKitConsoleSignInPage(ctx, client)
	if err != nil {
		return nil, err
	}
	session.ServiceKey = page.ServiceKey
	session.signInHeaders = page.signInHeaders()
	session.consoleSignIn = page

	completion := &signInCompletion{}
	srpCtx := withSignInCompletion(withSignInHeaders(ctx, session.signInHeaders), completion)
	err = performSRPLogin(srpCtx, client, creds, page.ServiceKey)
	if completion.grantCode != "" {
		page.Callback.Set("grantCode", completion.grantCode)
	}
	if err != nil {
		var tfaErr *TwoFactorRequiredError
		if errors.As(err, &tfaErr) {
			session.AppleIDSessionID = tfaErr.AppleIDSessionID
			session.SCNT = tfaErr.SCNT
			return session, fmt.Errorf("srp login failed: %w", err)
		}
		return nil, fmt.Errorf("srp login failed: %w", err)
	}
	return session, nil
}

// cachedTrustCookies returns the 2FA trust cookies of the account's cached
// App Store Connect and CloudKit Console sessions.
func cachedTrustCookies(username string) []persistedSession {
	var out []persistedSession
	if selection := resolveBackendSelection(); selection.backend != sessionBackendOff {
		if sess, _, ok, err := readSessionBySelection(selection, webSessionCacheKey(username)); err == nil && ok {
			out = append(out, trustCookiesOnly(sess))
		}
	}
	if sess, ok, err := readCloudKitConsoleSession(username); err == nil && ok {
		out = append(out, trustCookiesOnly(sess))
	}
	return out
}

// openCloudKitConsoleSignInPage follows the Console's redirect to its sign-in
// page and parses the widget configuration from it.
func openCloudKitConsoleSignInPage(ctx context.Context, client *http.Client) (*cloudKitConsoleSignInPage, error) {
	final, body, err := followCloudKitConsoleRedirects(ctx, client, http.MethodGet, cloudKitConsoleDashboard, nil)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(final.Hostname(), "idmsa.apple.com") {
		return nil, fmt.Errorf("CloudKit Console did not redirect to Apple sign-in (landed on %s)", final.Host)
	}
	return parseCloudKitConsoleSignInPage(final, body)
}

// FinishCloudKitConsoleSignIn completes a CloudKit Console sign-in after the
// password (and 2FA, when Apple asked for it) were accepted: it submits the
// sign-in page's callback form, as the page does, and checks that the
// Console API accepts the session.
func FinishCloudKitConsoleSignIn(ctx context.Context, session *AuthSession) error {
	if session == nil || session.Client == nil {
		return fmt.Errorf("session is required")
	}
	if err := ProbeCloudKitConsoleSession(ctx, session.Client); err == nil {
		return nil
	}
	page := session.consoleSignIn
	if page != nil && page.CallbackURL != "" {
		if _, _, err := followCloudKitConsoleRedirects(ctx, session.Client, http.MethodPost, page.CallbackURL, page.Callback); err != nil {
			return err
		}
		if err := ProbeCloudKitConsoleSession(ctx, session.Client); err == nil {
			return nil
		}
	}
	return RefreshCloudKitConsoleSession(ctx, session.Client)
}

// RefreshCloudKitConsoleSession reopens the Console with the session's Apple
// sign-in cookies, which Apple answers with a redirect back to the Console
// while the Apple Account session lasts, and checks the Console API again.
func RefreshCloudKitConsoleSession(ctx context.Context, client *http.Client) error {
	final, _, err := followCloudKitConsoleRedirects(ctx, client, http.MethodGet, cloudKitConsoleDashboard, nil)
	if err != nil {
		return err
	}
	if strings.EqualFold(final.Hostname(), "idmsa.apple.com") {
		return ErrCloudKitConsoleSessionRejected
	}
	return ProbeCloudKitConsoleSession(ctx, client)
}

// ProbeCloudKitConsoleSession reports whether the Console API accepts the
// client's cookies, with ErrCloudKitConsoleSessionRejected for 401 and 421.
func ProbeCloudKitConsoleSession(ctx context.Context, client *http.Client) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cloudKitConsoleAPIBase+"/users/current", nil)
	if err != nil {
		return err
	}
	SetCloudKitConsoleHeaders(req)
	resp, err := client.Do(req)
	if err != nil {
		logWebAuthHTTP("cloudkit_console_probe", req, nil, nil, err)
		return fmt.Errorf("CloudKit Console request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, cloudKitConsoleMaxPage))
	logWebAuthHTTP("cloudkit_console_probe", req, resp, nil, nil)
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == 421:
		return ErrCloudKitConsoleSessionRejected
	}
	return fmt.Errorf("CloudKit Console session check failed with status %d", resp.StatusCode)
}

// SetCloudKitConsoleHeaders sets the headers the Console's own requests to
// the Console API carry.
func SetCloudKitConsoleHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", cloudKitConsoleOrigin)
	req.Header.Set("Referer", cloudKitConsoleDashboard)
	req.Header.Set("User-Agent", "App-Store-Connect-CLI")
}

// followCloudKitConsoleRedirects sends one request and follows redirects
// among Apple hosts, logging every hop so --api-debug shows the chain. It
// returns the final URL and body.
func followCloudKitConsoleRedirects(ctx context.Context, client *http.Client, method, target string, form url.Values) (*url.URL, []byte, error) {
	hopClient := *client
	hopClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for hop := 0; ; hop++ {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequestWithContext(ctx, method, target, body)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15")
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", "https://idmsa.apple.com")
			req.Header.Set("Referer", target)
		}
		resp, err := hopClient.Do(req)
		if err != nil {
			logWebAuthHTTP("cloudkit_console_signin", req, nil, nil, err)
			return nil, nil, fmt.Errorf("CloudKit Console sign-in request failed: %w", err)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, cloudKitConsoleMaxPage))
		_ = resp.Body.Close()
		logWebAuthHTTP("cloudkit_console_signin", req, resp, nil, readErr)
		if readErr != nil {
			return nil, nil, fmt.Errorf("read CloudKit Console sign-in response: %w", readErr)
		}
		if resp.StatusCode < 300 || resp.StatusCode >= 400 {
			if resp.StatusCode >= 400 {
				return nil, nil, fmt.Errorf("CloudKit Console sign-in step %s %s returned status %d", method, req.URL.Host+req.URL.Path, resp.StatusCode)
			}
			return req.URL, data, nil
		}
		if hop >= cloudKitConsoleMaxRedirects {
			return nil, nil, fmt.Errorf("CloudKit Console sign-in stopped after %d redirects", cloudKitConsoleMaxRedirects)
		}
		location, err := req.URL.Parse(resp.Header.Get("Location"))
		if err != nil || location.Scheme != "https" || !isAppleHost(location.Hostname()) {
			return nil, nil, errors.New("CloudKit Console sign-in redirected outside Apple")
		}
		target, method, form = location.String(), http.MethodGet, nil
	}
}

func isAppleHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "apple.com" || strings.HasSuffix(host, ".apple.com")
}

func cloudKitConsoleSessionPath(username string) (string, error) {
	dir, err := webSessionCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, cloudKitConsoleSessionFilePrefix+webSessionCacheKey(username)+".json"), nil
}

// PersistCloudKitConsoleSession saves the session's Apple sign-in and Console
// cookies in the web session cache directory, beside the account's App Store
// Connect session, in a file of its own.
func PersistCloudKitConsoleSession(session *AuthSession) error {
	if session == nil || session.Client == nil || session.Client.Jar == nil {
		return nil
	}
	username := strings.TrimSpace(session.UserEmail)
	if username == "" {
		return fmt.Errorf("apple id is required")
	}
	if resolveBackendSelection().backend == sessionBackendOff {
		return fmt.Errorf("the web session cache is turned off (%s or %s); the CloudKit Console session cannot be saved", webSessionCacheEnabledEnv, webSessionBackendEnv)
	}
	jar := session.Client.Jar
	if tracked, ok := jar.(*sessionCookieTrackingJar); ok {
		jar = tracked.CookieJar
	}
	serialized, err := serializeCookieJarForURLs(jar, username, cloudKitConsoleCookieURLs())
	if err != nil {
		return err
	}
	raw, err := json.Marshal(serialized)
	if err != nil {
		return fmt.Errorf("failed to marshal CloudKit Console session: %w", err)
	}
	path, err := cloudKitConsoleSessionPath(username)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("failed to create session cache dir: %w", err)
	}
	return withSessionEntryLock(cloudKitConsoleSessionFilePrefix+webSessionCacheKey(username), func() error {
		tmp, err := createAndWriteSessionTempFile(path, raw)
		if err != nil {
			return fmt.Errorf("failed to write CloudKit Console session: %w", err)
		}
		defer tmp.cleanup()
		if err := publishSessionTempFile(tmp, path); err != nil {
			return fmt.Errorf("failed to finalize CloudKit Console session: %w", err)
		}
		return nil
	})
}

func readCloudKitConsoleSession(username string) (persistedSession, bool, error) {
	path, err := cloudKitConsoleSessionPath(username)
	if err != nil {
		return persistedSession{}, false, err
	}
	raw, err := readSessionCacheFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return persistedSession{}, false, nil
		}
		return persistedSession{}, false, err
	}
	var sess persistedSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return persistedSession{}, false, fmt.Errorf("%w: %w", errMalformedSessionFile, err)
	}
	if sess.Version != webSessionCacheVersion {
		return persistedSession{}, false, nil
	}
	return sess, true, nil
}

// LoadCloudKitConsoleSession returns a client holding the account's cached
// CloudKit Console cookies, or ErrCloudKitConsoleSessionMissing.
func LoadCloudKitConsoleSession(username string) (*AuthSession, error) {
	username = strings.TrimSpace(username)
	sess, ok, err := readCloudKitConsoleSession(username)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrCloudKitConsoleSessionMissing
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	if hydrateCookieJar(jar, sess) == 0 {
		return nil, ErrCloudKitConsoleSessionMissing
	}
	return &AuthSession{
		Client:          newWebHTTPClient(newSessionCookieTrackingJarWithCached(jar, &sess), http.DefaultTransport),
		UserEmail:       username,
		skipSessionInfo: true,
	}, nil
}

// CloudKitConsoleAppleIDs lists the Apple Accounts with a cached CloudKit
// Console session.
func CloudKitConsoleAppleIDs() ([]string, error) {
	dir, err := webSessionCacheDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, cloudKitConsoleSessionFilePrefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, err := readSessionCacheFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var sess persistedSession
		if json.Unmarshal(raw, &sess) != nil || strings.TrimSpace(sess.UserEmail) == "" {
			continue
		}
		ids = append(ids, strings.TrimSpace(sess.UserEmail))
	}
	return ids, nil
}

// DeleteCloudKitConsoleSession removes the account's cached CloudKit Console
// session. It reports whether one existed.
func DeleteCloudKitConsoleSession(username string) (bool, error) {
	path, err := cloudKitConsoleSessionPath(strings.TrimSpace(username))
	if err != nil {
		return false, err
	}
	var removed bool
	err = withSessionEntryLock(cloudKitConsoleSessionFilePrefix+webSessionCacheKey(username), func() error {
		if err := os.Remove(path); err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		removed = true
		return nil
	})
	return removed, err
}
