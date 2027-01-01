package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/pbkdf2"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleauth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/diagnosticoutput"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

const (
	// Apple auth endpoints used by the web session flow.
	authServiceURL    = "https://idmsa.apple.com/appleauth/auth"
	appStoreBaseURL   = "https://appstoreconnect.apple.com"
	olympusSessionURL = "https://appstoreconnect.apple.com/olympus/v1/session"
	irisV1BaseURL     = appStoreBaseURL + "/iris/v1"
	irisV2BaseURL     = appStoreBaseURL + "/iris/v2"
	olympusBaseURL    = appStoreBaseURL + "/olympus/v1"

	// Public production widget identifier shipped by Apple's ASC login page,
	// not an account credential. Fallback when the legacy config endpoint is absent.
	// Verified 2026-09-11: https://unpkg.apple.com/@maison/preauthorization-container@0.2.1/umd/chunks/ASC.BRGDgul9.js
	appStoreConnectWidgetKey = "e0b80c3bf78523bfe80974d320935bfa30add02e1bff88ec2166c6bd5a706c42"

	// Apple currently uses RFC5054 group 2048 + 32-byte derived password.
	srpClientSecretBytes  = 256
	srpDerivedPasswordLen = 32

	// Guardrails for unofficial web/iris calls.
	webMinRequestIntervalEnv     = "ASC_WEB_MIN_REQUEST_INTERVAL"
	defaultWebMinRequestInterval = 1 * time.Second
	minimumWebMinRequestInterval = 200 * time.Millisecond

	webAuthDiagnosticValueMaxBytes = 256
	webAuthDiagnosticCodeLimit     = 10
	webAuthDiagnosticMarker        = "..."
)

var (
	errTwoFactorRequired              = errors.New("two-factor authentication required")
	errInvalidAppleAccountCredentials = errors.New("incorrect Apple Account email or password")
	errAppleAccountActionRequired     = errors.New("complete the pending Apple Account web prompt in a browser (privacy acknowledgement or 2FA upgrade) and try again")

	// ErrInvalidAppleAccountCredentials reports rejected Apple Account
	// credentials during web login flows.
	ErrInvalidAppleAccountCredentials = errInvalidAppleAccountCredentials
	// ErrAppleAccountActionRequired reports a sign-in Apple holds until the
	// account owner completes a prompt on the Apple Account website.
	ErrAppleAccountActionRequired = errAppleAccountActionRequired
	// ErrTwoFactorCodeRejected reports a verification code Apple refused.
	ErrTwoFactorCodeRejected = appleauth.ErrTwoFactorCodeRejected
	// ErrInvalidProviderSelection reports a provider selection that matches
	// none of the account's providers.
	ErrInvalidProviderSelection = errors.New("invalid provider selection")
)

var webTLSRootBundlePaths = []string{
	"/etc/ssl/cert.pem",
	"/private/etc/ssl/cert.pem",
	"/opt/homebrew/etc/openssl@3/cert.pem",
	"/usr/local/etc/openssl@3/cert.pem",
}

var webDebugLogger = slog.New(slog.NewTextHandler(diagnosticoutput.Writer(os.Stderr), &slog.HandlerOptions{
	Level: slog.LevelInfo,
	ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
		if attr.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return attr
	},
}))

var webDebugEnabledFn = asc.ResolveDebugEnabled

var webAuthSignedQueryKeys = urlsanitize.CopyKeySet(urlsanitize.DefaultSignedQueryKeys)

var webAuthSensitiveQueryKeys = urlsanitize.MergeKeySets(
	urlsanitize.DefaultSensitiveQueryKeys,
	map[string]struct{}{
		"widgetkey": {},
		"code":      {},
		"scnt":      {},
	},
)

// AuthSession holds authenticated web-session state for internal API calls.
type AuthSession struct {
	Client           *http.Client
	ProviderID       int64
	PublicProviderID string
	ProviderName     string
	TeamID           string
	UserEmail        string
	DeveloperTeamID  string
	// Brokered marks a session a broker lends: it is never cached, and its
	// provider is the broker's to choose.
	Brokered bool

	// Continuation state needed after a 409 SRP completion response.
	ServiceKey       string
	AppleIDSessionID string
	SCNT             string

	// cachedUpdatedAt is the UpdatedAt stamp of the cached entry this session was
	// loaded from, zero for a freshly logged-in session. It lets a caller that
	// proves the loaded jar unusable delete only that entry, leaving a
	// replacement another process persisted in the meantime intact.
	cachedUpdatedAt  time.Time
	cachedGeneration string
	cachedSource     CachedSessionSource
	cachedSession    *persistedSession
	savedProvider    *AuthSession
	persistMu        sync.Mutex

	// Prepared 2FA delivery state so callers can request code delivery before prompting.
	twoFactorMethod        string
	twoFactorPhoneID       int
	twoFactorPhoneMode     string
	twoFactorDestination   string
	twoFactorCodeRequested bool
	twoFactorPreference    appleauth.TwoFactorPreference
	securityKeyChallenge   *appleauth.SecurityKeyChallenge
}

// ProviderSelection identifies the App Store Connect provider/team a web
// session should use. ProviderID is Apple's numeric provider id; PublicProviderID
// is the public team/provider id users usually recognize.
type ProviderSelection struct {
	ProviderID       int64
	PublicProviderID string
	// RefuseSwitchUnder names the setting that forbids moving the session to
	// another provider ("--read-only", "ASC_READ_ONLY" or "--dry-run"). When
	// set, a selection naming the session's current provider still succeeds,
	// but one naming another provider fails before the switch request.
	RefuseSwitchUnder string
}

// ProviderSwitchRefusedError reports a provider switch that was not sent
// because the command runs under read-only mode or --dry-run. Under read-only
// mode it matches readonly.ErrRefused, so it exits like every other read-only
// refusal.
type ProviderSwitchRefusedError struct {
	Setting             string
	CurrentProvider     string
	RequestedProvider   string
	RequestedProviderID int64
}

func (e *ProviderSwitchRefusedError) Error() string {
	return fmt.Sprintf("%s is set; refusing to switch the web session from provider %s to provider %s", e.Setting, e.CurrentProvider, e.RequestedProvider)
}

// Is reports readonly.ErrRefused for a read-only refusal; a --dry-run
// refusal is not read-only mode.
func (e *ProviderSwitchRefusedError) Is(target error) bool {
	return target == readonly.ErrRefused && e.Setting != "--dry-run"
}

func (s ProviderSelection) empty() bool {
	return s.ProviderID == 0 && strings.TrimSpace(s.PublicProviderID) == ""
}

// LoginCredentials holds Apple ID credentials.
type LoginCredentials struct {
	Username string
	Password string
}

// TwoFactorRequiredError signals that the caller must submit a 2FA code.
type TwoFactorRequiredError struct {
	AppleIDSessionID string
	SCNT             string
}

func (e *TwoFactorRequiredError) Error() string {
	return errTwoFactorRequired.Error()
}

type TwoFactorChallenge = appleauth.TwoFactorChallenge

const (
	twoFactorMethodTrustedDevice = appleauth.TwoFactorMethodTrustedDevice
	twoFactorMethodPhone         = appleauth.TwoFactorMethodPhone
)

// Client is an internal web API client using a web session cookie jar.
type Client struct {
	httpClient         *http.Client
	baseURL            string
	developerPortalURL string

	developerSessionMu    sync.Mutex
	developerCSRF         string
	developerCSRFTS       string
	developerTeamID       string
	developerTeamSelector string
	publicProviderID      string
	providerName          string
	session               *AuthSession

	// Requests are intentionally throttled to reduce pressure on fragile, unofficial
	// web-session endpoints and avoid bursty behavior against user accounts.
	minRequestInterval time.Duration
	rateLimitMu        sync.Mutex
	nextAllowedAt      time.Time
}

// ErrRequestNotSent marks a request that failed before it left asc, so a write
// it carried cannot have applied.
var ErrRequestNotSent = errors.New("the request was not sent to Apple")

// UnreadableResponseError reports a request Apple answered whose response
// body could not be read or decoded, or described another resource, so a
// write it carried may have applied.
type UnreadableResponseError struct {
	Err error
}

func (e *UnreadableResponseError) Error() string {
	return e.Err.Error()
}

func (e *UnreadableResponseError) Unwrap() error {
	return e.Err
}

// MalformedUpstreamResponse marks the failure as Apple's response, not a CLI
// defect.
func (e *UnreadableResponseError) MalformedUpstreamResponse() bool { return true }

// ChangeRequestError marks a failure of the request that makes a change, as
// opposed to the reads before it, so the change may have applied.
type ChangeRequestError struct {
	Err error
}

func (e *ChangeRequestError) Error() string { return e.Err.Error() }

func (e *ChangeRequestError) Unwrap() error { return e.Err }

// unreadableChangeError marks an answer to a change that arrived but could not
// be read, so the change may have applied.
func unreadableChangeError(err error) error {
	return &ChangeRequestError{Err: &UnreadableResponseError{Err: err}}
}

// APIError wraps non-2xx internal web API responses.
//
// The raw body is retained for internal classification and tests, but Error()
// intentionally avoids dumping response bodies that may contain sensitive data.
type APIError struct {
	Status         int
	AppleRequestID string
	CorrelationKey string
	rawBody        []byte
	// portalReason is populated only for review attachment mutations and App
	// Compliance answers. Those endpoints return the actionable refusal reason in errors[].detail, while
	// the general web API error contract intentionally keeps response details
	// redacted.
	portalReason  string
	requestMethod string
}

type sessionInfoStatusError struct {
	Status int
}

func (e *sessionInfoStatusError) Error() string {
	return fmt.Sprintf("failed to get session info with status %d", e.Status)
}

func (e *sessionInfoStatusError) HTTPStatusCode() int {
	if e == nil {
		return 0
	}
	return e.Status
}

// signinStatusError keeps the HTTP status of a sign-in request that Apple
// answered with an unexpected status, so the failure reports that status.
type signinStatusError struct {
	err    error
	status int
}

func (e *signinStatusError) Error() string       { return e.err.Error() }
func (e *signinStatusError) Unwrap() error       { return e.err }
func (e *signinStatusError) HTTPStatusCode() int { return e.status }

// TwoFactorFinalizationError reports that Apple accepted the submitted 2FA code
// but the follow-up App Store Connect session bootstrap failed. It is distinct
// from a rejected verification code: the code was already consumed, so callers
// must not describe this as a 2FA verification failure.
type TwoFactorFinalizationError struct {
	Status int
	Err    error
}

func (e *TwoFactorFinalizationError) Error() string {
	if e == nil {
		return "session bootstrap after 2fa failed"
	}
	if e.Status > 0 {
		if e.Err != nil {
			// Name the failing stage: trust and session-info both bootstrap the
			// session after an accepted code, and only the cause tells them apart.
			return fmt.Sprintf("session bootstrap returned status %d: %v", e.Status, e.Err)
		}
		return fmt.Sprintf("session bootstrap returned status %d", e.Status)
	}
	if e.Err != nil {
		return fmt.Sprintf("session bootstrap failed: %v", e.Err)
	}
	return "session bootstrap after 2fa failed"
}

func (e *TwoFactorFinalizationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *TwoFactorFinalizationError) HTTPStatusCode() int {
	if e == nil {
		return 0
	}
	return e.Status
}

// IsStaleSessionAfterTwoFactor reports whether a 2FA submission failed only
// because the reused cookie jar no longer authenticates against App Store
// Connect. Callers may discard the cached session and retry a fresh login once.
func IsStaleSessionAfterTwoFactor(err error) bool {
	var finalizeErr *TwoFactorFinalizationError
	if !errors.As(err, &finalizeErr) {
		return false
	}
	return finalizeErr.Status == http.StatusUnauthorized
}

func (e *APIError) Error() string {
	parts := []string{fmt.Sprintf("web api error (status %d)", e.Status)}
	if requestID := sanitizeWebAuthDiagnosticValue(e.AppleRequestID); requestID != "" {
		parts = append(parts, fmt.Sprintf("request_id=%s", requestID))
	}
	if correlationKey := sanitizeWebAuthDiagnosticValue(e.CorrelationKey); correlationKey != "" {
		parts = append(parts, fmt.Sprintf("correlation_key=%s", correlationKey))
	}
	if codes := boundedWebAuthDiagnosticCodes(extractServiceErrorCodes(e.rawBody)); len(codes) > 0 {
		parts = append(parts, fmt.Sprintf("codes=%v", codes))
	}
	if reason := strings.TrimSpace(e.portalReason); reason != "" {
		parts = append(parts, fmt.Sprintf("reason=%s", reason))
	}
	return strings.Join(parts, ", ")
}

func (e *APIError) HTTPStatusCode() int {
	if e == nil {
		return 0
	}
	return e.Status
}

// OutcomeUnknown reports whether Apple may have applied a write it answered
// with this error: a 408 or 5xx can follow an applied write.
func (e *APIError) OutcomeUnknown() bool {
	return e.Status == http.StatusRequestTimeout || e.Status >= http.StatusInternalServerError
}

// RejectedRequest returns the method of the request Apple rejected and the
// first error code it sent. The path is left out: it is not an App Store
// Connect API path, and it holds app and resource IDs.
func (e *APIError) RejectedRequest() (method, code string) {
	if e == nil {
		return "", ""
	}
	if codes := extractServiceErrorCodes(e.rawBody); len(codes) > 0 {
		code = codes[0]
	}
	return e.requestMethod, code
}

// rawResponseBody exposes the body to package-internal helpers only.
func (e *APIError) rawResponseBody() []byte {
	return e.rawBody
}

func logWebAuthHTTP(stage string, req *http.Request, resp *http.Response, body []byte, err error) {
	if !webDebugEnabledFn() {
		return
	}
	webDebugLogger.Info("web auth http", webAuthHTTPLogFields(stage, req, resp, body, err)...)
}

func webAuthHTTPLogFields(stage string, req *http.Request, resp *http.Response, body []byte, err error) []any {
	fields := []any{
		"stage", strings.TrimSpace(stage),
	}
	if req != nil {
		fields = append(
			fields,
			"method", req.Method,
			"url", sanitizeWebAuthURLForLog(req.URL.String()),
		)
	}
	if resp != nil {
		fields = append(fields, "status", resp.StatusCode)
		if requestID := sanitizeWebAuthDiagnosticValue(extractAppleRequestID(resp.Header)); requestID != "" {
			fields = append(fields, "request_id", requestID)
		}
		if correlationKey := sanitizeWebAuthDiagnosticValue(resp.Header.Get("X-Apple-Jingle-Correlation-Key")); correlationKey != "" {
			fields = append(fields, "correlation_key", correlationKey)
		}
		if codes := boundedWebAuthDiagnosticCodes(extractServiceErrorCodes(body)); len(codes) > 0 {
			fields = append(fields, "codes", strings.Join(codes, ","))
		}
		if cookies := setCookieLogSummary(resp); cookies != "" {
			fields = append(fields, "set_cookie", cookies)
		}
	}
	if err != nil {
		errorText := err.Error()
		if req != nil && isTransactionTaxFinanceRequestURL(req.URL) {
			errorText = sanitizeTransactionTaxTransportError(err)
		} else if req != nil && isDSASellerInfoRequestURL(req.URL) {
			errorText = "DSA status request failed"
		}
		fields = append(fields, "error", errorText)
	}
	return fields
}

// setCookieLogSummary describes each Set-Cookie by name, scope, and lifetime.
// Cookie values and other attributes are never included.
func setCookieLogSummary(resp *http.Response) string {
	cookies := resp.Cookies()
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		scope := "host-only"
		if domain := strings.TrimPrefix(cookie.Domain, "."); domain != "" {
			scope = "domain=" + domain
		}
		lifetime := "session"
		switch {
		case cookie.MaxAge < 0:
			lifetime = "deletion"
		case cookie.MaxAge > 0:
			lifetime = "persistent"
		case !cookie.Expires.IsZero() && !cookie.Expires.After(time.Now()):
			lifetime = "deletion"
		case !cookie.Expires.IsZero():
			lifetime = "persistent"
		}
		part := sanitizeWebAuthDiagnosticValue(cookie.Name) + " " + sanitizeWebAuthDiagnosticValue(scope)
		if cookie.Path != "" {
			part += " path=" + sanitizeWebAuthDiagnosticValue(cookie.Path)
		}
		parts = append(parts, part+" "+lifetime)
	}
	return strings.Join(parts, "; ")
}

func sanitizeWebAuthDiagnosticValue(value string) string {
	return sanitizeWebDiagnosticText(value, webAuthDiagnosticValueMaxBytes)
}

func sanitizeWebDiagnosticText(value string, maxBytes int) string {
	value = strings.TrimSpace(asc.SanitizeTerminalText(value))
	if len(value) <= maxBytes {
		return value
	}

	prefixLimit := maxBytes - len(webAuthDiagnosticMarker)
	for prefixLimit > 0 && !utf8.ValidString(value[:prefixLimit]) {
		prefixLimit--
	}
	return value[:prefixLimit] + webAuthDiagnosticMarker
}

func boundedWebAuthDiagnosticCodes(codes []string) []string {
	bounded := make([]string, 0, min(len(codes), webAuthDiagnosticCodeLimit+1))
	omitted := 0
	for _, code := range codes {
		if value := sanitizeWebAuthDiagnosticValue(code); value == "" {
			continue
		} else if len(bounded) < webAuthDiagnosticCodeLimit {
			bounded = append(bounded, value)
		} else {
			omitted++
		}
	}
	if omitted == 0 {
		return bounded
	}
	return append(bounded, fmt.Sprintf("... and %d more", omitted))
}

func sanitizeTransactionTaxTransportError(err error) string {
	if class := urlsanitize.ClassifyTransportFailure(err); class != "" {
		return "transaction tax request failed (" + class + ")"
	}
	return "transaction tax request failed"
}

func extractAppleRequestID(headers http.Header) string {
	if len(headers) == 0 {
		return ""
	}
	return headerValueCaseInsensitive(headers, "X-Apple-Request-UUID")
}

func sanitizeWebAuthURLForLog(rawURL string) string {
	sanitized := urlsanitize.SanitizeURLForLog(rawURL, webAuthSignedQueryKeys, webAuthSensitiveQueryKeys)
	if parsed, err := url.Parse(sanitized); err == nil && isDSASellerInfoRequestURL(parsed) {
		parsed.Path = "/v1/accounts/[REDACTED]/sellerInfo"
		parsed.RawPath = ""
		return parsed.String()
	}
	return sanitizeWebAuthFinanceJobPath(sanitized)
}

// sanitizeWebAuthFinanceJobPath removes opaque finance identifiers from debug
// request paths and query values. These identifiers are not useful in a
// diagnostic log; unlike signed query values, they cannot be removed by the
// generic URL sanitizer.
func sanitizeWebAuthFinanceJobPath(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) < 4 ||
		segments[0] != "WebObjects" ||
		segments[1] != "iTunesConnect.woa" ||
		segments[2] != "ra" ||
		segments[3] != "paymentConsolidation" {
		return rawURL
	}
	for index := 4; index+1 < len(segments); index++ {
		switch segments[index] {
		case "providers", "sapVendorNumbers", "reports":
			if strings.TrimSpace(segments[index+1]) != "" {
				segments[index+1] = "[REDACTED]"
			}
		}
	}
	parsed.Path = "/" + strings.Join(segments, "/")
	parsed.RawPath = ""
	query := parsed.Query()
	for key := range query {
		if strings.EqualFold(key, "regionCurrencyIds") {
			query.Set(key, "[REDACTED]")
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

type signinInitResponse struct {
	Iteration  int             `json:"iteration"`
	Salt       string          `json:"salt"`
	Protocol   string          `json:"protocol"`
	ServerPubB string          `json:"b"`
	Challenge  json.RawMessage `json:"c"`
}

type sessionProviderInfo struct {
	ProviderID       int64  `json:"providerId"`
	PublicProviderID string `json:"publicProviderId"`
	Name             string `json:"name"`
}

func (p sessionProviderInfo) named() bool {
	return p.ProviderID != 0 || strings.TrimSpace(p.PublicProviderID) != ""
}

type sessionInfo struct {
	Provider           sessionProviderInfo   `json:"provider"`
	AvailableProviders []sessionProviderInfo `json:"availableProviders"`
	User               struct {
		EmailAddress string `json:"emailAddress"`
	} `json:"user"`
}

type authOptionsResponse = appleauth.AuthOptionsResponse

type twoFAVerificationFailedError struct {
	Kind   string
	Status int
	Body   []byte
}

func (e *twoFAVerificationFailedError) Error() string {
	codes := boundedWebAuthDiagnosticCodes(extractServiceErrorCodes(e.Body))
	if len(codes) > 0 {
		return fmt.Sprintf("%s 2fa failed (status %d, codes=%v)", e.Kind, e.Status, codes)
	}
	return fmt.Sprintf("%s 2fa failed (status %d)", e.Kind, e.Status)
}

func (e *twoFAVerificationFailedError) Is(target error) bool {
	if target != ErrTwoFactorCodeRejected || e.Kind == "phone-request" {
		return false
	}
	return e.Status == http.StatusBadRequest
}

func (e *twoFAVerificationFailedError) HTTPStatusCode() int {
	if e == nil {
		return 0
	}
	return e.Status
}

// newWebHTTPClient builds a session client on base: a base *http.Transport is
// cloned with the web TLS settings, any other RoundTripper is used as given.
func newWebHTTPClient(jar http.CookieJar, base http.RoundTripper) *http.Client {
	transport, ok := base.(*http.Transport)
	if !ok {
		return &http.Client{
			Jar:       jar,
			Timeout:   asc.ResolveTimeout(),
			Transport: base,
		}
	}

	cloned := transport.Clone()
	cloned.TLSHandshakeTimeout = 30 * time.Second
	applyDarwinTLSRootFallback(cloned)

	return &http.Client{
		Jar:       jar,
		Timeout:   asc.ResolveTimeout(),
		Transport: cloned,
	}
}

func loadWebRootCAPoolFromPaths(paths []string) *x509.CertPool {
	return loadWebRootCAPoolFromPathsWithBase(nil, paths)
}

func loadWebRootCAPoolFromPathsWithBase(base *x509.CertPool, paths []string) *x509.CertPool {
	if len(paths) == 0 {
		if base == nil {
			return nil
		}
		return base
	}
	pool := base
	if pool == nil {
		pool = x509.NewCertPool()
	}
	appended := false
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		pemData, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if pool.AppendCertsFromPEM(pemData) {
			appended = true
		}
	}
	if !appended && base == nil {
		return nil
	}
	return pool
}

func resolveDarwinTLSRootPool() *x509.CertPool {
	systemPool, err := x509.SystemCertPool()
	if err == nil && systemPool != nil {
		return loadWebRootCAPoolFromPathsWithBase(systemPool.Clone(), webTLSRootBundlePaths)
	}
	return loadWebRootCAPoolFromPaths(webTLSRootBundlePaths)
}

func applyDarwinTLSRootFallback(transport *http.Transport) {
	if transport == nil || runtime.GOOS != "darwin" {
		return
	}
	if transport.TLSClientConfig != nil && transport.TLSClientConfig.RootCAs != nil {
		return
	}
	rootPool := resolveDarwinTLSRootPool()
	if rootPool == nil {
		return
	}
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{RootCAs: rootPool}
		return
	}
	clonedTLS := transport.TLSClientConfig.Clone()
	clonedTLS.RootCAs = rootPool
	transport.TLSClientConfig = clonedTLS
}

var requestPacingDisabledForTesting bool

// DisableRequestPacingForTesting turns off web request pacing for mock-server
// tests. The returned function restores the previous behavior.
func DisableRequestPacingForTesting() func() {
	previous := requestPacingDisabledForTesting
	requestPacingDisabledForTesting = true
	return func() { requestPacingDisabledForTesting = previous }
}

func resolveWebMinRequestInterval() time.Duration {
	if requestPacingDisabledForTesting {
		return 0
	}
	raw := strings.TrimSpace(os.Getenv(webMinRequestIntervalEnv))
	if raw == "" {
		return defaultWebMinRequestInterval
	}
	if millis, err := strconv.Atoi(raw); err == nil {
		interval := time.Duration(millis) * time.Millisecond
		if interval < minimumWebMinRequestInterval {
			return minimumWebMinRequestInterval
		}
		return interval
	}
	interval, err := time.ParseDuration(raw)
	if err != nil {
		return defaultWebMinRequestInterval
	}
	if interval < minimumWebMinRequestInterval {
		return minimumWebMinRequestInterval
	}
	return interval
}

func parseSigninInitResponse(data []byte) (*signinInitResponse, error) {
	var result signinInitResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("failed to decode signin init response: %w", err)}
	}
	if len(result.Challenge) == 0 || bytes.Equal(result.Challenge, []byte("null")) {
		return nil, fmt.Errorf("signin init response missing challenge")
	}
	return &result, nil
}

// NewClient creates an internal web API client from an authenticated session.
func NewClient(session *AuthSession) *Client {
	client := &Client{
		httpClient:         session.Client,
		baseURL:            irisV1BaseURL,
		publicProviderID:   strings.TrimSpace(session.PublicProviderID),
		providerName:       strings.TrimSpace(session.ProviderName),
		developerTeamID:    strings.TrimSpace(session.DeveloperTeamID),
		session:            session,
		minRequestInterval: resolveWebMinRequestInterval(),
	}
	return client
}

// Login performs Apple ID SRP authentication and returns a web session.
//
// If 2FA is required, Login returns a non-nil partial session and an error
// wrapping *TwoFactorRequiredError. The caller can continue with SubmitTwoFactorCode.
func Login(ctx context.Context, creds LoginCredentials) (*AuthSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create cookie jar: %w", err)
	}
	client := newWebHTTPClient(jar, http.DefaultTransport)
	return loginWithHTTPClient(ctx, client, creds)
}

// LoginWithClient performs Apple ID SRP authentication reusing an existing HTTP
// client. This is used for best-effort relogin attempts that should preserve
// Apple trust cookies from a cached session. A jar hydrated from the cache
// contributes only those cookies; see trustedSignInClient.
func LoginWithClient(ctx context.Context, client *http.Client, creds LoginCredentials) (*AuthSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		return nil, fmt.Errorf("client is required")
	}
	if client.Jar == nil {
		return nil, fmt.Errorf("client jar is required")
	}
	signInClient, cached, err := trustedSignInClient(client)
	if err != nil {
		return nil, err
	}
	session, err := loginWithHTTPClient(ctx, signInClient, creds)
	if session != nil {
		session.cachedSession = cached
	}
	return session, err
}

// trustedSignInClient copies a client hydrated from the session cache onto a
// jar holding only Apple's trust cookies. The cache narrows Domain cookies to
// host-only copies, so a myacinfo issued by the new sign-in would land beside
// the cached one instead of replacing it. The jar sends the older cookie first
// and Apple reads only the first, rejecting a session it has just accepted.
func trustedSignInClient(client *http.Client) (*http.Client, *persistedSession, error) {
	tracked, ok := client.Jar.(*sessionCookieTrackingJar)
	if !ok {
		return client, nil, nil
	}
	tracked.mu.Lock()
	cached := tracked.cached
	tracked.mu.Unlock()
	if cached == nil {
		return client, nil, nil
	}

	trusted := trustCookiesOnly(*cached)
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create cookie jar: %w", err)
	}
	hydrateCookieJar(jar, trusted)
	signInClient := *client
	signInClient.Jar = newSessionCookieTrackingJarWithCached(jar, &trusted)
	return &signInClient, &trusted, nil
}

func trustCookiesOnly(sess persistedSession) persistedSession {
	cookies := make(map[string][]pCookie, len(sess.Cookies))
	for origin, list := range sess.Cookies {
		for _, cookie := range list {
			if isAppleTrustCookieName(cookie.Name) {
				cookies[origin] = append(cookies[origin], cookie)
			}
		}
	}
	sess.Cookies = cookies
	return sess
}

func ensureSessionCookieTrackingJar(client *http.Client) {
	if client == nil || client.Jar == nil {
		return
	}
	if _, ok := client.Jar.(*sessionCookieTrackingJar); ok {
		return
	}
	client.Jar = newSessionCookieTrackingJar(client.Jar)
}

func applySessionInfo(session *AuthSession, info *sessionInfo) {
	if session == nil || info == nil {
		return
	}
	session.ProviderID = info.Provider.ProviderID
	session.PublicProviderID = strings.TrimSpace(info.Provider.PublicProviderID)
	session.ProviderName = strings.TrimSpace(info.Provider.Name)
	session.TeamID = fmt.Sprintf("%d", info.Provider.ProviderID)
	session.UserEmail = strings.TrimSpace(info.User.EmailAddress)
}

func loginWithHTTPClient(ctx context.Context, client *http.Client, creds LoginCredentials) (*AuthSession, error) {
	if strings.TrimSpace(creds.Username) == "" {
		return nil, fmt.Errorf("apple id is required")
	}
	if strings.TrimSpace(creds.Password) == "" {
		return nil, fmt.Errorf("password is required")
	}
	ensureSessionCookieTrackingJar(client)

	serviceKey, err := getAuthServiceKey(ctx, client)
	if err != nil {
		return nil, fmt.Errorf("could not load Apple login configuration; password authentication has not started. Run with --api-debug for request details: %w", err)
	}

	if err := performSRPLogin(ctx, client, creds, serviceKey); err != nil {
		var tfaErr *TwoFactorRequiredError
		if errors.As(err, &tfaErr) {
			partial := &AuthSession{
				Client:           client,
				ServiceKey:       serviceKey,
				AppleIDSessionID: tfaErr.AppleIDSessionID,
				SCNT:             tfaErr.SCNT,
				UserEmail:        strings.TrimSpace(creds.Username),
			}
			return partial, fmt.Errorf("srp login failed: %w", err)
		}
		return nil, fmt.Errorf("srp login failed: %w", err)
	}

	if ChecksCloudKitConsoleSession(ctx) {
		if err := ProbeCloudKitConsoleSession(ctx, client); err != nil {
			return nil, err
		}
		return &AuthSession{Client: client, ServiceKey: serviceKey, UserEmail: strings.TrimSpace(creds.Username)}, nil
	}
	info, err := getSessionInfo(ctx, client)
	if err != nil {
		return nil, fmt.Errorf("failed to get session info: %w", err)
	}

	session := &AuthSession{
		Client:     client,
		ServiceKey: serviceKey,
	}
	applySessionInfo(session, info)
	return session, nil
}

func getAuthServiceKey(ctx context.Context, client *http.Client) (string, error) {
	if key, err := getAuthServiceKeyFromSignout(ctx, client); err == nil {
		return key, nil
	} else if ctx.Err() != nil {
		return "", ctx.Err()
	}
	ctx, cancel := requestContext(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", "https://appstoreconnect.apple.com/olympus/v1/app/config?hostname=itunesconnect.apple.com", nil)
	if err != nil {
		return "", fmt.Errorf("failed to build auth service key request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		logWebAuthHTTP("auth_service_key", req, nil, nil, err)
		return "", fmt.Errorf("failed to fetch auth service key: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := readSigninAnswer("auth_service_key", req, resp)
	if err != nil {
		return "", fmt.Errorf("failed to read auth service key response: %w", err)
	}
	logWebAuthHTTP("auth_service_key", req, resp, body, nil)
	if resp.StatusCode == http.StatusNotFound {
		if webDebugEnabledFn() {
			webDebugLogger.Info("using public App Store Connect widget key", "stage", "auth_service_key_fallback")
		}
		return appStoreConnectWidgetKey, nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", &signinStatusError{err: fmt.Errorf("failed to fetch auth service key (status %d)", resp.StatusCode), status: resp.StatusCode}
	}

	var payload struct {
		AuthServiceKey string `json:"authServiceKey"`
		ServiceKey     string `json:"serviceKey"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", &UnreadableResponseError{Err: fmt.Errorf("failed to decode auth service key response: %w", err)}
	}
	serviceKey := strings.TrimSpace(payload.AuthServiceKey)
	if serviceKey == "" {
		serviceKey = strings.TrimSpace(payload.ServiceKey)
	}
	if serviceKey == "" {
		return "", fmt.Errorf("auth service key is empty")
	}
	return serviceKey, nil
}

func getAuthServiceKeyFromSignout(ctx context.Context, client *http.Client) (string, error) {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, appStoreBaseURL+"/logout", nil)
	if err != nil {
		return "", err
	}

	// The Location header carries Apple's current public widget key. Sending
	// session cookies or following that redirect could sign the user out.
	// Keep the caller's transport (including TLS configuration) and timeout.
	discoveryClient := *client
	discoveryClient.Jar = nil
	discoveryClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := discoveryClient.Do(req)
	if err != nil {
		// net/http errors can include a malformed Location containing the key.
		// Discovery is best effort; log only a generic failure before fallback.
		err = errors.New("sign-out service key discovery request failed")
		logWebAuthHTTP("auth_service_key_discovery", req, nil, nil, err)
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	logWebAuthHTTP("auth_service_key_discovery", req, resp, nil, nil)

	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return "", fmt.Errorf("sign-out service key discovery returned status %d", resp.StatusCode)
	}
	location, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || location.Scheme != "https" || !strings.EqualFold(location.Host, "idmsa.apple.com") || location.User != nil || location.Path != "/appleauth/signout" {
		return "", errors.New("sign-out service key discovery returned an invalid redirect")
	}
	query, err := url.ParseQuery(location.RawQuery)
	if err != nil {
		return "", errors.New("sign-out service key discovery returned an invalid query")
	}
	keys := query["widgetKey"]
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" {
		return "", errors.New("sign-out service key discovery omitted a unique service key")
	}
	return strings.TrimSpace(keys[0]), nil
}

// srpGroup2048 returns the RFC 5054 Appendix A parameters. Callers use both
// integers as read-only operands.
var srpGroup2048 = sync.OnceValues(func() (*big.Int, *big.Int) {
	const prime = "AC6BDB41324A9A9BF166DE5E1389582FAF72B6651987EE07FC3192943DB56050" +
		"A37329CBB4A099ED8193E0757767A13DD52312AB4B03310DCD7F48A9DA04FD50" +
		"E8083969EDB767B0CF6095179A163AB3661A05FBD5FAAAE82918A9962F0B93B8" +
		"55F97993EC975EEAA80D740ADBF4FF747359D041D5C33EA71D281E446B14773B" +
		"CA97B43A23FB801676BD207A436C6481F1D2B9078717461A5B9D32E688F87748" +
		"544523B524B0D57D5EA77A2775D2ECFA032CFBDBF52FB3786160279004E57AE6" +
		"AF874E7303CE53299CCC041C7BC308D82A5698F3A8D0C38271AE35F8E9DBFBB6" +
		"94B5C803D89F7AE435DE236D525F54759B65E372FCD68EF20FA7111F9E4AFF73"
	n, ok := new(big.Int).SetString(prime, 16)
	if !ok {
		panic("invalid RFC 5054 2048-bit SRP modulus")
	}
	return n, big.NewInt(2)
})

func performSRPLogin(ctx context.Context, client *http.Client, creds LoginCredentials, serviceKey string) error {
	n, g := srpGroup2048()

	a, A, initResp, err := startSRPSignin(ctx, client, strings.TrimSpace(creds.Username), serviceKey)
	if err != nil {
		return err
	}

	salt, err := base64.StdEncoding.DecodeString(initResp.Salt)
	if err != nil {
		return fmt.Errorf("failed to decode salt: %w", err)
	}

	preparedPassword, err := preparePasswordForProtocol(creds.Password, initResp.Protocol)
	if err != nil {
		return err
	}
	derivedPassword := pbkdf2.Key(preparedPassword, salt, initResp.Iteration, srpDerivedPasswordLen, sha256.New)

	serverB, err := base64.StdEncoding.DecodeString(initResp.ServerPubB)
	if err != nil {
		return fmt.Errorf("failed to decode server public B: %w", err)
	}

	m1, m2, err := calculateSRPProof(strings.TrimSpace(creds.Username), a, A, n, g, serverB, derivedPassword, salt)
	if err != nil {
		return fmt.Errorf("failed to calculate SRP proof: %w", err)
	}

	hashcash, err := getHashcash(ctx, client, serviceKey)
	if err != nil {
		return fmt.Errorf("failed to compute hashcash: %w", err)
	}

	if err := signinComplete(ctx, client, strings.TrimSpace(creds.Username), m1, m2, initResp.Challenge, serviceKey, hashcash); err != nil {
		var serviceErr *SigninServiceError
		if errors.As(err, &serviceErr) {
			return err
		}
		return fmt.Errorf("signin complete failed: %w", err)
	}

	return nil
}

// signinInitRefusedOnceCode is Apple's refusal of a first signin/init that a
// second attempt gets past. For some accounts Apple answers the first
// signin/init with 400 and this code, and accepts the next one, sent straight
// away with a new client key and the scnt from the refusal. The browser does
// the same on Apple's sign-in page.
const signinInitRefusedOnceCode = "-900007"

// startSRPSignin sends signin/init with a fresh SRP client key, and once more
// with a new key when Apple refuses the first attempt with
// signinInitRefusedOnceCode. It returns the client secret a, the public value
// A that Apple accepted, and Apple's answer.
func startSRPSignin(ctx context.Context, client *http.Client, username, serviceKey string) (*big.Int, *big.Int, *signinInitResponse, error) {
	n, g := srpGroup2048()
	var continuation signinInitContinuation
	for attempt := 0; ; attempt++ {
		aBytes := make([]byte, srpClientSecretBytes)
		if _, err := rand.Read(aBytes); err != nil {
			return nil, nil, nil, fmt.Errorf("failed to generate ephemeral key: %w", err)
		}
		a := new(big.Int).SetBytes(aBytes)
		A := new(big.Int).Exp(g, a, n)
		aBase64 := base64.StdEncoding.EncodeToString(A.Bytes())

		initResp, err := signinInit(ctx, client, username, aBase64, serviceKey, continuation)
		if err == nil {
			return a, A, initResp, nil
		}
		var serviceErr *SigninServiceError
		if !errors.As(err, &serviceErr) {
			return nil, nil, nil, fmt.Errorf("signin init failed: %w", err)
		}
		if attempt > 0 || !serviceErr.refusedFirstInit() {
			return nil, nil, nil, err
		}
		continuation = serviceErr.initContinuation
	}
}

func preparePasswordForProtocol(password, protocol string) ([]byte, error) {
	passwordDigest := sha256.Sum256([]byte(password))
	switch protocol {
	case "s2k":
		return passwordDigest[:], nil
	case "s2k_fo":
		return []byte(hex.EncodeToString(passwordDigest[:])), nil
	default:
		return nil, fmt.Errorf("unsupported SRP protocol %q", protocol)
	}
}

func calculateSRPProof(username string, a, A, n, g *big.Int, serverB, derivedPassword, salt []byte) (string, string, error) {
	bHex := hex.EncodeToString(serverB)
	saltHex := hex.EncodeToString(salt)
	aHex := numToHex(A)
	derivedPasswordHex := hex.EncodeToString(derivedPassword)

	x, err := calcXHex(derivedPasswordHex, saltHex)
	if err != nil {
		return "", "", err
	}

	k, err := calcK(n, g)
	if err != nil {
		return "", "", err
	}

	u, err := calcU(n, aHex, bHex)
	if err != nil {
		return "", "", err
	}
	if u.Sign() == 0 {
		return "", "", fmt.Errorf("invalid SRP scrambling parameter")
	}

	B := new(big.Int).SetBytes(serverB)

	gx := new(big.Int).Exp(g, x, n)
	kgx := new(big.Int).Mul(k, gx)
	kgx.Mod(kgx, n)
	base := new(big.Int).Sub(B, kgx)
	base.Mod(base, n)
	if base.Sign() < 0 {
		base.Add(base, n)
	}
	exp := new(big.Int).Add(a, new(big.Int).Mul(u, x))
	S := new(big.Int).Exp(base, exp, n)

	kHex, err := shaHex(numToHex(S))
	if err != nil {
		return "", "", err
	}

	m1Hex, err := calcM(n, g, username, saltHex, aHex, bHex, kHex)
	if err != nil {
		return "", "", err
	}

	m2Hex, err := calcHAMK(aHex, m1Hex, kHex)
	if err != nil {
		return "", "", err
	}

	m1Bytes, err := hex.DecodeString(m1Hex)
	if err != nil {
		return "", "", fmt.Errorf("failed to decode m1 proof: %w", err)
	}
	m2Bytes, err := hex.DecodeString(m2Hex)
	if err != nil {
		return "", "", fmt.Errorf("failed to decode m2 proof: %w", err)
	}

	return base64.StdEncoding.EncodeToString(m1Bytes), base64.StdEncoding.EncodeToString(m2Bytes), nil
}

func calcXHex(derivedPasswordHex, saltHex string) (*big.Int, error) {
	if _, err := hex.DecodeString(derivedPasswordHex); err != nil {
		return nil, fmt.Errorf("invalid derived password hex: %w", err)
	}
	if _, err := hex.DecodeString(saltHex); err != nil {
		return nil, fmt.Errorf("invalid salt hex: %w", err)
	}

	inner, err := shaHex("3a" + derivedPasswordHex)
	if err != nil {
		return nil, err
	}
	outer, err := shaHex(saltHex + inner)
	if err != nil {
		return nil, err
	}

	x := new(big.Int)
	if _, ok := x.SetString(outer, 16); !ok {
		return nil, fmt.Errorf("failed to parse x value")
	}
	return x, nil
}

func calcK(n, g *big.Int) (*big.Int, error) {
	return hashWithPadding(n, numToHex(n), numToHex(g))
}

func calcU(n *big.Int, aHex, bHex string) (*big.Int, error) {
	return hashWithPadding(n, aHex, bHex)
}

func calcM(n, g *big.Int, username, saltHex, aHex, bHex, kHex string) (string, error) {
	hn, err := hashWithPadding(n, numToHex(n))
	if err != nil {
		return "", err
	}
	hg, err := hashWithPadding(n, numToHex(g))
	if err != nil {
		return "", err
	}
	hxor := new(big.Int).Xor(hn, hg)

	input := numToHex(hxor) + shaStringHex(username) + saltHex + aHex + bHex + kHex
	raw, err := hex.DecodeString(input)
	if err != nil {
		return "", fmt.Errorf("failed to decode M input: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func calcHAMK(aHex, mHex, kHex string) (string, error) {
	raw, err := hex.DecodeString(aHex + mHex + kHex)
	if err != nil {
		return "", fmt.Errorf("failed to decode H_AMK input: %w", err)
	}
	sum := sha256.Sum256(raw)
	return numToHex(new(big.Int).SetBytes(sum[:])), nil
}

func hashWithPadding(n *big.Int, values ...string) (*big.Int, error) {
	nHexLen := len(fmt.Sprintf("%x", n))
	nLen := 2 * (((nHexLen * 4) + 7) >> 3)

	var input strings.Builder
	for _, value := range values {
		if value == "" {
			continue
		}
		hexValue := strings.ToLower(value)
		if len(hexValue) > nLen {
			return nil, fmt.Errorf("bit width mismatch for value")
		}
		input.WriteString(strings.Repeat("0", nLen-len(hexValue)))
		input.WriteString(hexValue)
	}

	digestHex, err := shaHex(input.String())
	if err != nil {
		return nil, err
	}

	result := new(big.Int)
	if _, ok := result.SetString(digestHex, 16); !ok {
		return nil, fmt.Errorf("failed to parse hash result")
	}
	result.Mod(result, n)
	return result, nil
}

func shaHex(hexValue string) (string, error) {
	raw, err := hex.DecodeString(hexValue)
	if err != nil {
		return "", fmt.Errorf("invalid hex input: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func shaStringHex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func numToHex(number *big.Int) string {
	hexValue := strings.ToLower(number.Text(16))
	if len(hexValue)%2 == 1 {
		hexValue = "0" + hexValue
	}
	return hexValue
}

func getHashcash(ctx context.Context, client *http.Client, serviceKey string) (string, error) {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	endpoint := authServiceURL + "/signin?widgetKey=" + url.QueryEscape(serviceKey)
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")

	resp, err := client.Do(req)
	if err != nil {
		logWebAuthHTTP("hashcash", req, nil, nil, err)
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	logWebAuthHTTP("hashcash", req, resp, nil, nil)

	if resp.StatusCode != http.StatusOK {
		return "", &signinStatusError{err: fmt.Errorf("failed to fetch hashcash challenge (status %d)", resp.StatusCode), status: resp.StatusCode}
	}

	bitsValue := strings.TrimSpace(resp.Header.Get("X-Apple-HC-Bits"))
	challenge := strings.TrimSpace(resp.Header.Get("X-Apple-HC-Challenge"))
	if bitsValue == "" || challenge == "" {
		return "", nil
	}
	bits, err := strconv.Atoi(bitsValue)
	if err != nil {
		return "", fmt.Errorf("invalid hashcash bits %q: %w", bitsValue, err)
	}
	return makeHashcash(bits, challenge, time.Now().UTC()), nil
}

func makeHashcash(bits int, challenge string, now time.Time) string {
	date := now.Format("20060102150405")
	for counter := 0; ; counter++ {
		candidate := fmt.Sprintf("1:%d:%s:%s::%d", bits, date, challenge, counter)
		sum := sha1.Sum([]byte(candidate))
		if hasLeadingZeroBits(sum[:], bits) {
			return candidate
		}
	}
}

func hasLeadingZeroBits(sum []byte, bits int) bool {
	fullBytes := bits / 8
	remainingBits := bits % 8

	for i := 0; i < fullBytes; i++ {
		if sum[i] != 0 {
			return false
		}
	}
	if remainingBits == 0 {
		return true
	}
	mask := byte(0xFF << (8 - remainingBits))
	return (sum[fullBytes] & mask) == 0
}

// copyJarCookiesToHeader copies the jar's cookies for req into an explicit
// Cookie header. Use it only when the request is sent by a client whose Jar
// is nil: net/http appends the jar's cookies after any explicit header, so
// calling it for a jar-backed client sends every cookie twice.
func copyJarCookiesToHeader(client *http.Client, req *http.Request) {
	if client == nil || client.Jar == nil || req == nil || req.URL == nil {
		return
	}
	for _, c := range client.Jar.Cookies(req.URL) {
		if c != nil {
			req.AddCookie(appleCookieForRequest(c))
		}
	}
}

// appleCookieForRequest applies fastlane's DES trust-cookie workaround
// (spaceship/lib/spaceship/client.rb, send_shared_login_request): Apple's
// sign-in service expects the two-factor trust cookie value in quotes. Go's
// cookie jar keeps the quotes Apple sent, but a cached jar hydrated from disk
// does not, so quote the value explicitly.
func appleCookieForRequest(c *http.Cookie) *http.Cookie {
	if c == nil || c.Quoted || !isAppleTrustCookieName(c.Name) {
		return c
	}
	quoted := *c
	quoted.Value = strings.Trim(quoted.Value, `"`)
	quoted.Quoted = true
	return &quoted
}

func isAppleTrustCookieName(name string) bool {
	return strings.Contains(name, "DES")
}

// signinInitContinuation carries the headers from a refused signin/init that
// Apple expects on the attempt that follows it.
type signinInitContinuation struct {
	scnt      string
	sessionID string
}

func signinInit(ctx context.Context, client *http.Client, username, aBase64, serviceKey string, continuation signinInitContinuation) (*signinInitResponse, error) {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	reqBody := map[string]any{
		"accountName": username,
		"protocols":   []string{"s2k", "s2k_fo"},
		"a":           aBase64,
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal signin init payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", authServiceURL+"/signin/init", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Apple-Widget-Key", serviceKey)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json, text/javascript")
	if continuation.scnt != "" {
		req.Header.Set("scnt", continuation.scnt)
	}
	if continuation.sessionID != "" {
		req.Header.Set("X-Apple-ID-Session-Id", continuation.sessionID)
	}

	resp, err := client.Do(req)
	if err != nil {
		logWebAuthHTTP("signin_init", req, nil, nil, err)
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := readSigninAnswer("signin_init", req, resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read signin init response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		sensitive := signinRequestSecrets(client, req, username, aBase64)
		logWebAuthHTTPFailure("signin_init", req, resp, respBody, sensitive)
		serviceErr := newSigninServiceError("signin_init", resp, respBody, sensitive)
		serviceErr.initContinuation = signinInitContinuation{
			scnt:      strings.TrimSpace(resp.Header.Get("scnt")),
			sessionID: strings.TrimSpace(resp.Header.Get("X-Apple-ID-Session-Id")),
		}
		return nil, serviceErr
	}
	logWebAuthHTTP("signin_init", req, resp, respBody, nil)
	return parseSigninInitResponse(respBody)
}

func signinComplete(ctx context.Context, client *http.Client, username, m1, m2 string, challenge json.RawMessage, serviceKey, hashcash string) error {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	reqBody := struct {
		AccountName string          `json:"accountName"`
		RememberMe  bool            `json:"rememberMe"`
		M1          string          `json:"m1"`
		M2          string          `json:"m2"`
		C           json.RawMessage `json:"c"`
	}{
		AccountName: username,
		RememberMe:  false,
		M1:          m1,
		M2:          m2,
		C:           challenge,
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("failed to marshal signin complete payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", authServiceURL+"/signin/complete?isRememberMeEnabled=false", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Apple-Widget-Key", serviceKey)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json, text/javascript")
	if strings.TrimSpace(hashcash) != "" {
		req.Header.Set("X-Apple-HC", hashcash)
	}

	resp, err := client.Do(req)
	if err != nil {
		logWebAuthHTTP("signin_complete", req, nil, nil, err)
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := readSigninAnswer("signin_complete", req, resp)
	if err != nil {
		return fmt.Errorf("failed to read signin complete response: %w", err)
	}
	if resp.StatusCode == http.StatusOK {
		logWebAuthHTTP("signin_complete", req, resp, respBody, nil)
		return nil
	}
	if resp.StatusCode == http.StatusConflict {
		logWebAuthHTTP("signin_complete", req, resp, respBody, nil)
		return &TwoFactorRequiredError{
			AppleIDSessionID: strings.TrimSpace(resp.Header.Get("X-Apple-ID-Session-Id")),
			SCNT:             strings.TrimSpace(resp.Header.Get("scnt")),
		}
	}
	sensitive := signinRequestSecrets(client, req, username, m1, m2, hashcash)
	logWebAuthHTTPFailure("signin_complete", req, resp, respBody, sensitive)
	if isAppleAccountActionRequiredSigninComplete(resp.StatusCode, respBody) {
		return errAppleAccountActionRequired
	}
	if isInvalidAppleAccountCredentialsSigninComplete(resp.StatusCode, respBody) {
		return &signinStatusError{err: errInvalidAppleAccountCredentials, status: resp.StatusCode}
	}
	return newSigninServiceError("signin_complete", resp, respBody, sensitive)
}

// readSigninAnswer reads the body of a sign-in answer. The status of an error
// answer is Apple's verdict, so when its body is cut off, the partial body is
// dropped and the caller reports the status.
func readSigninAnswer(stage string, req *http.Request, resp *http.Response) ([]byte, error) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		logWebAuthHTTP(stage, req, resp, nil, err)
		if resp.StatusCode >= http.StatusBadRequest {
			return nil, nil
		}
		return nil, err
	}
	return body, nil
}

func getSessionInfo(ctx context.Context, client *http.Client) (*sessionInfo, error) {
	return getSessionInfoAt(ctx, client, olympusSessionURL)
}

func getSessionInfoAt(ctx context.Context, client *http.Client, endpoint string) (*sessionInfo, error) {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, err
	}

	resp, err := client.Do(req)
	if err != nil {
		logWebAuthHTTP("session_info", req, nil, nil, err)
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := readSigninAnswer("session_info", req, resp)
	if err != nil {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("failed to read session info response: %w", err)}
	}
	logWebAuthHTTP("session_info", req, resp, respBody, nil)
	if resp.StatusCode != http.StatusOK {
		return nil, &sessionInfoStatusError{Status: resp.StatusCode}
	}

	var result sessionInfo
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("failed to decode session info: %w", err)}
	}
	if strings.TrimSpace(result.User.EmailAddress) == "" && !result.Provider.named() && !slices.ContainsFunc(result.AvailableProviders, sessionProviderInfo.named) {
		return nil, &UnreadableResponseError{Err: errors.New("session info names no account or provider")}
	}
	return &result, nil
}

func providerSelectionDescription(selection ProviderSelection) string {
	parts := make([]string, 0, 2)
	if selection.ProviderID != 0 {
		parts = append(parts, fmt.Sprintf("provider-id=%d", selection.ProviderID))
	}
	if publicID := strings.TrimSpace(selection.PublicProviderID); publicID != "" {
		parts = append(parts, fmt.Sprintf("public-provider-id=%s", publicID))
	}
	return strings.Join(parts, " ")
}

func providerSummary(provider sessionProviderInfo) string {
	name := strings.TrimSpace(provider.Name)
	publicID := strings.TrimSpace(provider.PublicProviderID)
	parts := []string{fmt.Sprintf("%d", provider.ProviderID)}
	if publicID != "" {
		parts = append(parts, publicID)
	}
	if name != "" {
		parts = append(parts, name)
	}
	return strings.Join(parts, " / ")
}

func availableProviderSummaries(info *sessionInfo) string {
	if info == nil {
		return ""
	}
	providers := info.AvailableProviders
	if len(providers) == 0 && info.Provider.ProviderID != 0 {
		providers = []sessionProviderInfo{info.Provider}
	}
	summaries := make([]string, 0, len(providers))
	for _, provider := range providers {
		summaries = append(summaries, providerSummary(provider))
	}
	return strings.Join(summaries, ", ")
}

type invalidProviderSelectionError struct {
	message string
}

func newInvalidProviderSelectionError(format string, args ...any) error {
	return invalidProviderSelectionError{message: fmt.Sprintf(format, args...)}
}

func (e invalidProviderSelectionError) Error() string { return e.message }

func (e invalidProviderSelectionError) Is(target error) bool {
	return target == ErrInvalidProviderSelection
}

func resolveProviderSelection(info *sessionInfo, selection ProviderSelection) (sessionProviderInfo, error) {
	if info == nil {
		return sessionProviderInfo{}, fmt.Errorf("session info is required")
	}
	publicID := strings.TrimSpace(selection.PublicProviderID)
	providers := info.AvailableProviders
	if len(providers) == 0 && info.Provider.ProviderID != 0 {
		providers = []sessionProviderInfo{info.Provider}
	}

	var matched *sessionProviderInfo
	for i := range providers {
		provider := providers[i]
		idMatches := selection.ProviderID != 0 && provider.ProviderID == selection.ProviderID
		publicMatches := publicID != "" && strings.EqualFold(strings.TrimSpace(provider.PublicProviderID), publicID)
		if selection.ProviderID != 0 && publicID != "" {
			switch {
			case idMatches && publicMatches:
				matched = &provider
			case idMatches:
				return sessionProviderInfo{}, newInvalidProviderSelectionError("provider selection mismatch: provider-id %d is %q, not %q", selection.ProviderID, strings.TrimSpace(provider.PublicProviderID), publicID)
			case publicMatches:
				return sessionProviderInfo{}, newInvalidProviderSelectionError("provider selection mismatch: public-provider-id %q is provider-id %d, not %d", publicID, provider.ProviderID, selection.ProviderID)
			}
			continue
		}
		switch {
		case idMatches && publicID != "" && !publicMatches:
			return sessionProviderInfo{}, newInvalidProviderSelectionError("provider selection mismatch: provider-id %d is %q, not %q", selection.ProviderID, strings.TrimSpace(provider.PublicProviderID), publicID)
		case idMatches || publicMatches:
			matched = &provider
		}
	}
	if matched == nil {
		available := availableProviderSummaries(info)
		if available == "" {
			return sessionProviderInfo{}, newInvalidProviderSelectionError("provider selection %s did not match any available providers", providerSelectionDescription(selection))
		}
		return sessionProviderInfo{}, newInvalidProviderSelectionError("provider selection %s did not match any available providers (available: %s)", providerSelectionDescription(selection), available)
	}
	return *matched, nil
}

// SelectProvider switches an authenticated web session to a specific App Store
// Connect provider/team using Apple's private olympus session endpoint.
func SelectProvider(ctx context.Context, session *AuthSession, selection ProviderSelection) error {
	if selection.empty() {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if session == nil || session.Client == nil {
		return fmt.Errorf("web session is required")
	}

	info, err := getSessionInfo(ctx, session.Client)
	if err != nil {
		return fmt.Errorf("failed to get session info: %w", err)
	}
	selected, err := resolveProviderSelection(info, selection)
	if err != nil {
		return err
	}
	if info.Provider.ProviderID == selected.ProviderID {
		applySessionInfo(session, info)
		session.DeveloperTeamID = ""
		return nil
	}
	if session.Brokered {
		return newInvalidProviderSelectionError("the brokered web session is on provider %s, which only the broker's owner can change", providerSummary(info.Provider))
	}
	if setting := strings.TrimSpace(selection.RefuseSwitchUnder); setting != "" {
		return &ProviderSwitchRefusedError{
			Setting:             setting,
			CurrentProvider:     providerSummary(info.Provider),
			RequestedProvider:   providerSummary(selected),
			RequestedProviderID: selected.ProviderID,
		}
	}

	payload, err := json.Marshal(map[string]any{
		"provider": map[string]int64{
			"providerId": selected.ProviderID,
		},
	})
	if err != nil {
		return fmt.Errorf("failed to build provider selection payload: %w", err)
	}
	requestCtx, cancel := requestContext(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, olympusSessionURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "olympus-ui")

	resp, err := session.Client.Do(req)
	if err != nil {
		logWebAuthHTTP("select_provider", req, nil, nil, err)
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := readSigninAnswer("select_provider", req, resp)
	if err != nil {
		return fmt.Errorf("failed to read provider selection response: %w", err)
	}
	logWebAuthHTTP("select_provider", req, resp, body, nil)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &signinStatusError{err: fmt.Errorf("failed to select provider %s with status %d", providerSummary(selected), resp.StatusCode), status: resp.StatusCode}
	}

	refreshed, err := getSessionInfo(ctx, session.Client)
	if err != nil {
		return fmt.Errorf("failed to refresh session info after provider selection: %w", err)
	}
	if refreshed.Provider.ProviderID != selected.ProviderID {
		return fmt.Errorf("provider selection did not take effect: selected %d but session reports %d", selected.ProviderID, refreshed.Provider.ProviderID)
	}
	applySessionInfo(session, refreshed)
	session.DeveloperTeamID = ""
	return nil
}

func isSessionInfoAuthExpired(err error) bool {
	var statusErr *sessionInfoStatusError
	if !errors.As(err, &statusErr) {
		return false
	}
	switch statusErr.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return true
	default:
		return false
	}
}

func appleSessionHeaders(session *AuthSession) http.Header {
	header := make(http.Header)
	header.Set("X-Apple-ID-Session-Id", session.AppleIDSessionID)
	header.Set("X-Apple-Widget-Key", session.ServiceKey)
	header.Set("scnt", session.SCNT)
	return header
}

func getAuthOptions(ctx context.Context, session *AuthSession) (*authOptionsResponse, error) {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", authServiceURL, nil)
	if err != nil {
		return nil, err
	}
	for key, values := range appleSessionHeaders(session) {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	req.Header.Set("Accept", "application/json")

	resp, err := session.Client.Do(req)
	if err != nil {
		logWebAuthHTTP("auth_options", req, nil, nil, err)
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := readSigninAnswer("auth_options", req, resp)
	if err != nil {
		return nil, fmt.Errorf("failed to read auth options response: %w", err)
	}
	logWebAuthHTTP("auth_options", req, resp, body, nil)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("auth options failed: %w", &APIError{Status: resp.StatusCode, AppleRequestID: extractAppleRequestID(resp.Header)})
	}

	var result authOptionsResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("failed to parse auth options: %w", err)}
	}
	return &result, nil
}

func requestPhoneCode(ctx context.Context, session *AuthSession, phoneID int, mode string) error {
	payload := map[string]any{
		"phoneNumber": map[string]int{"id": phoneID},
		"mode":        mode,
	}
	status, respBody, err := appleauth.DoTwoFactorJSONRequest(
		ctx,
		session.Client,
		appleSessionHeaders(session),
		"request_phone_2fa",
		http.MethodPut,
		authServiceURL+"/verify/phone",
		payload,
		json.Marshal,
		func(req *http.Request) {
		},
		logWebAuthHTTP,
	)
	if err != nil {
		var marshalErr *appleauth.MarshalPayloadError
		if errors.As(err, &marshalErr) {
			return fmt.Errorf("failed to marshal phone request payload: %w", err)
		}
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	return &twoFAVerificationFailedError{Kind: "phone-request", Status: status, Body: respBody}
}

func PrepareTwoFactorChallenge(ctx context.Context, session *AuthSession) (*TwoFactorChallenge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if session == nil || session.Client == nil {
		return nil, fmt.Errorf("session is required")
	}
	if session.ServiceKey == "" || session.AppleIDSessionID == "" || session.SCNT == "" {
		return nil, fmt.Errorf("session is missing 2fa continuation state")
	}
	if session.securityKeyChallenge != nil {
		return &TwoFactorChallenge{Method: appleauth.TwoFactorMethodSecurityKey, SecurityKey: session.securityKeyChallenge}, nil
	}
	challenge, err := appleauth.PrepareTwoFactorChallenge(ctx, session, func(ctx context.Context) (*appleauth.AuthOptions, error) {
		opts, err := getAuthOptions(ctx, session)
		if err != nil {
			return nil, err
		}
		return opts.AuthOptions(), nil
	})
	if err == nil && challenge != nil && challenge.SecurityKey != nil {
		session.securityKeyChallenge = challenge.SecurityKey
		session.SetPreparedTwoFactorState(appleauth.TwoFactorMethodSecurityKey, 0, "", "", false)
	}
	return challenge, wrapWebTwoFactorFlowError(err)
}

func EnsureTwoFactorCodeRequested(ctx context.Context, session *AuthSession) (*TwoFactorChallenge, error) {
	challenge, err := appleauth.EnsureTwoFactorCodeRequested(
		ctx,
		session,
		func(ctx context.Context) (*appleauth.AuthOptions, error) {
			opts, err := getAuthOptions(ctx, session)
			if err != nil {
				return nil, err
			}
			return opts.AuthOptions(), nil
		},
		func(ctx context.Context, phoneID int, mode string) error {
			return requestPhoneCode(ctx, session, phoneID, mode)
		},
	)
	return challenge, wrapWebTwoFactorFlowError(err)
}

func submitTrustedDeviceCode(ctx context.Context, session *AuthSession, code string) error {
	payload := map[string]any{
		"securityCode": map[string]string{"code": code},
	}
	status, respBody, err := appleauth.DoTwoFactorJSONRequest(
		ctx,
		session.Client,
		appleSessionHeaders(session),
		"trusted_device_2fa",
		http.MethodPost,
		authServiceURL+"/verify/trusteddevice/securitycode",
		payload,
		json.Marshal,
		func(req *http.Request) {
		},
		logWebAuthHTTP,
	)
	if err != nil {
		var marshalErr *appleauth.MarshalPayloadError
		if errors.As(err, &marshalErr) {
			return fmt.Errorf("failed to marshal trusted-device payload: %w", err)
		}
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	return &twoFAVerificationFailedError{Kind: "trusted-device", Status: status, Body: respBody}
}

func submitPhoneCode(ctx context.Context, session *AuthSession, code string, phoneID int, mode string) error {
	payload := map[string]any{
		"securityCode": map[string]string{"code": code},
		"phoneNumber":  map[string]int{"id": phoneID},
		"mode":         mode,
	}
	status, respBody, err := appleauth.DoTwoFactorJSONRequest(
		ctx,
		session.Client,
		appleSessionHeaders(session),
		"phone_2fa",
		http.MethodPost,
		authServiceURL+"/verify/phone/securitycode",
		payload,
		json.Marshal,
		func(req *http.Request) {
		},
		logWebAuthHTTP,
	)
	if err != nil {
		var marshalErr *appleauth.MarshalPayloadError
		if errors.As(err, &marshalErr) {
			return fmt.Errorf("failed to marshal phone payload: %w", err)
		}
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	return &twoFAVerificationFailedError{Kind: "phone", Status: status, Body: respBody}
}

func finalizeTwoFactor(ctx context.Context, session *AuthSession) error {
	requestCtx, cancel := requestContext(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, "GET", authServiceURL+"/2sv/trust", nil)
	if err != nil {
		return err
	}
	for key, values := range appleSessionHeaders(session) {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	req.Header.Set("Accept", "application/json")

	resp, err := session.Client.Do(req)
	if err != nil {
		logWebAuthHTTP("finalize_2fa_trust", req, nil, nil, err)
		return &TwoFactorFinalizationError{Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := readSigninAnswer("finalize_2fa_trust", req, resp)
	if err != nil {
		return &TwoFactorFinalizationError{Err: fmt.Errorf("failed to read 2fa trust response: %w", err)}
	}
	logWebAuthHTTP("finalize_2fa_trust", req, resp, body, nil)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Apple consumed the submitted code before this request ran, so a
		// failure here is a session bootstrap failure, not a verification
		// failure. Carry the HTTP status the same way the session-info path
		// does so a stale reused cookie jar is recognized and retried fresh
		// instead of being reported as a wrong code.
		return &TwoFactorFinalizationError{
			Status: resp.StatusCode,
			Err:    fmt.Errorf("2fa trust failed with status %d", resp.StatusCode),
		}
	}
	_ = body
	if ChecksCloudKitConsoleSession(ctx) {
		if err := ProbeCloudKitConsoleSession(ctx, session.Client); err != nil {
			var statusErr *signinStatusError
			if errors.As(err, &statusErr) {
				return &TwoFactorFinalizationError{Status: statusErr.status, Err: err}
			}
			if errors.Is(err, ErrCloudKitConsoleSessionRejected) {
				return &TwoFactorFinalizationError{Status: http.StatusUnauthorized, Err: err}
			}
			return &TwoFactorFinalizationError{Err: err}
		}
		return nil
	}

	info, err := getSessionInfo(ctx, session.Client)
	if err != nil {
		// The 2FA code was already accepted, so this is a session bootstrap
		// failure, not a verification failure. Carry the HTTP status so callers
		// can recognize a stale cookie jar and retry fresh.
		var statusErr *sessionInfoStatusError
		if errors.As(err, &statusErr) {
			return &TwoFactorFinalizationError{Status: statusErr.Status, Err: err}
		}
		return &TwoFactorFinalizationError{Err: err}
	}
	applySessionInfo(session, info)
	return nil
}

// SubmitTwoFactorCode completes a pending 2FA challenge for an existing session.
func SubmitTwoFactorCode(ctx context.Context, session *AuthSession, code string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if session == nil || session.Client == nil {
		return fmt.Errorf("session is required")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return fmt.Errorf("2fa code is required")
	}
	if session.ServiceKey == "" || session.AppleIDSessionID == "" || session.SCNT == "" {
		return fmt.Errorf("session is missing 2fa continuation state")
	}
	err := appleauth.SubmitTwoFactorCode(
		ctx,
		session,
		code,
		func(ctx context.Context) (*appleauth.AuthOptions, error) {
			opts, err := getAuthOptions(ctx, session)
			if err != nil {
				return nil, err
			}
			return opts.AuthOptions(), nil
		},
		func(ctx context.Context, phoneID int, mode string) error {
			return requestPhoneCode(ctx, session, phoneID, mode)
		},
		func(ctx context.Context, code string) error {
			return submitTrustedDeviceCode(ctx, session, code)
		},
		func(ctx context.Context, code string, phoneID int, mode string) error {
			return submitPhoneCode(ctx, session, code, phoneID, mode)
		},
		func(ctx context.Context) error {
			return finalizeTwoFactor(ctx, session)
		},
	)
	return wrapWebTwoFactorFlowError(err)
}

func extractServiceErrorCodes(respBody []byte) []string {
	if codes := appleauth.ExtractServiceErrorCodes(respBody); len(codes) > 0 {
		return codes
	}
	var payload struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return nil
	}
	codes := make([]string, 0, len(payload.Errors))
	for _, responseError := range payload.Errors {
		if code := strings.TrimSpace(responseError.Code); code != "" {
			codes = append(codes, code)
		}
	}
	return codes
}

func isReviewAttachmentMutation(method, path string) bool {
	if !strings.EqualFold(strings.TrimSpace(method), http.MethodPost) {
		return false
	}
	switch strings.TrimSpace(path) {
	case "/subscriptionSubmissions", "/inAppPurchaseSubmissions", "/reviewSubmissionItems":
		return true
	default:
		return false
	}
}

// extractWebPortalErrorReason keeps the actionable refusal text from the
// review attachment endpoints without exposing a raw response body. The
// general web API error contract deliberately omits details because other
// private endpoints can echo sensitive values.
func extractWebPortalErrorReason(respBody []byte) string {
	var payload struct {
		Errors []struct {
			Title  string `json:"title"`
			Detail string `json:"detail"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return ""
	}

	reasons := make([]string, 0, len(payload.Errors))
	for _, responseError := range payload.Errors {
		title := sanitizeWebPortalErrorText(responseError.Title)
		detail := sanitizeWebPortalErrorText(responseError.Detail)
		switch {
		case title != "" && detail != "":
			reasons = append(reasons, title+": "+detail)
		case title != "":
			reasons = append(reasons, title)
		case detail != "":
			reasons = append(reasons, detail)
		}
	}
	return sanitizeWebPortalErrorText(strings.Join(reasons, "; "))
}

func sanitizeWebPortalErrorText(value string) string {
	value = strings.TrimSpace(asc.SanitizeTerminalText(value))
	const maxLength = 500
	valueRunes := []rune(value)
	if len(valueRunes) > maxLength {
		return string(valueRunes[:maxLength]) + "..."
	}
	return value
}

// Apple currently returns -20101 when signin/complete rejects SRP credentials.
func isInvalidAppleAccountCredentialsSigninComplete(status int, respBody []byte) bool {
	if status != http.StatusUnauthorized {
		return false
	}
	for _, code := range extractServiceErrorCodes(respBody) {
		if code == "-20101" {
			return true
		}
	}
	return false
}

func isAppleAccountActionRequiredSigninComplete(status int, respBody []byte) bool {
	return appleauth.IsAppleAccountActionRequiredSigninComplete(status, respBody)
}

// waitForRateLimit waits for the client's turn to send. It fails with
// ErrRequestNotSent when ctx ends first.
func (c *Client) waitForRateLimit(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: %w", ErrRequestNotSent, err)
		}
		if c == nil || c.minRequestInterval <= 0 {
			return nil
		}
		c.rateLimitMu.Lock()
		now := time.Now()
		if c.nextAllowedAt.IsZero() || !now.Before(c.nextAllowedAt) {
			c.nextAllowedAt = now.Add(c.minRequestInterval)
			c.rateLimitMu.Unlock()
			return nil
		}
		wait := time.Until(c.nextAllowedAt)
		c.rateLimitMu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
		}
	}
}

func cloneHeaders(headers http.Header) http.Header {
	if len(headers) == 0 {
		return make(http.Header)
	}
	cloned := make(http.Header, len(headers))
	for key, values := range headers {
		copied := make([]string, len(values))
		copy(copied, values)
		cloned[key] = copied
	}
	return cloned
}

func irisRequestHeaders() http.Header {
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	headers.Set("X-Requested-With", "XMLHttpRequest")
	headers.Set("Origin", appStoreBaseURL)
	headers.Set("Referer", appStoreBaseURL+"/")
	return headers
}

func (c *Client) doRequest(ctx context.Context, method, path string, body any) ([]byte, error) {
	return c.doRequestBase(ctx, c.baseURL, method, path, body, irisRequestHeaders())
}

func (c *Client) doRequestBase(ctx context.Context, baseURL, method, path string, body any, headers http.Header) ([]byte, error) {
	return c.doRequestBaseWithHTTPClient(c.httpClient, ctx, baseURL, method, path, body, headers)
}

func (c *Client) doRequestBaseWithHTTPClient(client *http.Client, ctx context.Context, baseURL, method, path string, body any, headers http.Header) ([]byte, error) {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	send, err := c.prepareRequest(client, ctx, baseURL, method, path, body, headers)
	if err != nil {
		return nil, err
	}
	// Reads are retried on transient failures; writes are sent once.
	answer, err := asc.RetryIdempotent(ctx, method, func() ([]byte, error) {
		body, err := send()
		// A redacted DSA error is marked already. Marked twice, it would still
		// look retryable after the last attempt.
		if asc.IsTransientTransportError(err) && !asc.IsRetryable(err) {
			return nil, &asc.RetryableError{Err: err}
		}
		return body, err
	})
	if err != nil && readonly.IsMutatingMethod(method) && !readonly.HasReadIntent(ctx) {
		return nil, &ChangeRequestError{Err: err}
	}
	return answer, err
}

// withoutChange takes the mark of a request that makes a change off the
// failure of one that only checks a form.
func withoutChange(err error) error {
	if change, ok := errors.AsType[*ChangeRequestError](err); ok {
		return change.Err
	}
	return err
}

// requestContext bounds one web request, retries included, by the request
// timeout unless ctx already has a deadline.
func requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, asc.ResolveTimeout())
}

// doRequestBaseOnce sends a request exactly once, for a caller that runs its
// own retry loop or whose request must not be repeated.
func (c *Client) doRequestBaseOnce(client *http.Client, ctx context.Context, baseURL, method, path string, body any, headers http.Header) ([]byte, error) {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	send, err := c.prepareRequest(client, ctx, baseURL, method, path, body, headers)
	if err != nil {
		return nil, err
	}
	return send()
}

func (c *Client) prepareRequest(client *http.Client, ctx context.Context, baseURL, method, path string, body any, headers http.Header) (func() ([]byte, error), error) {
	fullURL := strings.TrimSpace(path)
	if !strings.HasPrefix(fullURL, "https://") && !strings.HasPrefix(fullURL, "http://") {
		fullURL = strings.TrimRight(baseURL, "/") + path
	}
	if err := readonly.Check(ctx, method, readonly.Target(fullURL)); err != nil {
		return nil, err
	}

	var jsonBody []byte
	if body != nil {
		var err error
		jsonBody, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request body: %w", err)
		}
	}
	return func() ([]byte, error) {
		return c.sendRequest(client, ctx, method, fullURL, path, jsonBody, headers)
	}, nil
}

func (c *Client) sendRequest(client *http.Client, ctx context.Context, method, fullURL, path string, jsonBody []byte, headers http.Header) ([]byte, error) {
	if err := c.waitForRateLimit(ctx); err != nil {
		return nil, err
	}

	var reqBody io.Reader
	if jsonBody != nil {
		reqBody = bytes.NewReader(jsonBody)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header = cloneHeaders(headers)
	if strings.TrimSpace(req.Header.Get("Content-Type")) == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.TrimSpace(req.Header.Get("Accept")) == "" {
		req.Header.Set("Accept", "application/json")
	}

	resp, err := client.Do(req)
	if err != nil {
		logWebAuthHTTP("iris_request", req, nil, nil, err)
		if isDSASellerInfoRequestURL(req.URL) {
			return nil, redactedDSAError(ctx, "DSA status request failed", err)
		}
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		logWebAuthHTTP("iris_request", req, resp, nil, err)
		if resp.StatusCode < 400 {
			if isDSASellerInfoRequestURL(req.URL) {
				return nil, redactedDSAError(ctx, "DSA status response could not be read", err)
			}
			return nil, &UnreadableResponseError{Err: fmt.Errorf("failed to read response: %w", err)}
		}
		// The status is Apple's verdict. Drop the partial body: callers search
		// error text for refusals that a different write can resolve.
		respBody = nil
	} else {
		logWebAuthHTTP("iris_request", req, resp, respBody, nil)
	}

	appleRequestID := extractAppleRequestID(resp.Header)
	correlationKey := strings.TrimSpace(resp.Header.Get("X-Apple-Jingle-Correlation-Key"))

	// A redirect that turns a write into a GET, for example to a sign-in page,
	// answers a different request.
	if resp.StatusCode < 400 && resp.Request != nil && resp.Request.Method != method {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("the %s request was redirected to another page instead of answered; the web session may have ended", method)}
	}
	if resp.StatusCode >= 400 {
		apiErr := &APIError{
			Status:         resp.StatusCode,
			AppleRequestID: appleRequestID,
			CorrelationKey: correlationKey,
			rawBody:        respBody,
			requestMethod:  method,
		}
		if isReviewAttachmentMutation(method, path) || isAppComplianceAnswer(method, path) {
			apiErr.portalReason = extractWebPortalErrorReason(respBody)
		}
		if asc.IsRetryableStatus(resp.StatusCode) {
			return nil, &asc.RetryableError{Err: apiErr, RetryAfter: asc.ParseRetryAfter(resp.Header.Get("Retry-After"))}
		}
		return nil, apiErr
	}
	return respBody, nil
}
