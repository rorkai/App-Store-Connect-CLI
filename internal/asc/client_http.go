package asc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ratebudget"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

func (c *Client) validateRequest(ctx context.Context, method, path string) error {
	if err := validateAPIPath(path); err != nil {
		return err
	}
	if err := readonly.Check(ctx, method, readonly.Target(path)); err != nil {
		return err
	}
	if err := c.validateRequestHost(path); err != nil {
		return err
	}
	return c.validateEnterpriseOperation(ctx, method, path)
}

// newRequest creates a new HTTP request with JWT authentication and returns the
// active API key ID paired with the request's token.
func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, string, error) {
	if err := c.validateRequest(ctx, method, path); err != nil {
		return nil, "", err
	}

	// Generate JWT token
	token, keyID, err := c.requestAuth(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("failed to generate JWT: %w", err)
	}

	url := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		url = c.apiBaseURL() + path
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create request: %w", err)
	}
	if req.URL.User != nil {
		return nil, "", fmt.Errorf("rejected request URL containing userinfo")
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	return req, keyID, nil
}

// validateRequestHost keeps an absolute URL from carrying a token to the API it
// was not signed for.
func (c *Client) validateRequestHost(target string) error {
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		return nil
	}
	parsedURL, err := url.Parse(target)
	if err != nil {
		return fmt.Errorf("invalid request URL: %w", err)
	}
	if parsedURL.User != nil {
		return fmt.Errorf("rejected request URL containing userinfo")
	}

	expectedHost := ascAPIHost
	if c.enterprise {
		expectedHost = enterpriseAPIHost
	}
	host := strings.TrimSuffix(strings.ToLower(parsedURL.Hostname()), ".")
	if host != expectedHost && (c.enterprise || IsAPIHost(host)) {
		return fmt.Errorf("rejected request URL from host %q (expected %q)", parsedURL.Host, expectedHost)
	}
	if c.enterprise && (parsedURL.Scheme != "https" || parsedURL.Host != expectedHost) {
		return fmt.Errorf("rejected request URL %q (expected https://%s)", parsedURL.Scheme+"://"+parsedURL.Host, expectedHost)
	}
	return nil
}

// requestAuth returns the bearer token and active key ID for a single request.
func (c *Client) requestAuth(ctx context.Context) (string, string, error) {
	now := time.Now()
	if c.bearer != nil {
		return c.bearer.currentWithKeyID(ctx, now)
	}

	c.jwtMu.Lock()
	defer c.jwtMu.Unlock()

	if c.cachedJWT != "" && now.Before(c.cachedJWTExpiresAt.Add(-jwtRefreshSkew)) {
		return c.cachedJWT, c.keyID, nil
	}

	generate := GenerateJWT
	if c.enterprise {
		generate = GenerateEnterpriseJWT
	}
	signedToken, err := generate(c.keyID, c.issuerID, c.privateKey)
	if err != nil {
		return "", "", err
	}

	c.cachedJWT = signedToken
	// Round(0) drops the monotonic reading, which stops while the computer
	// sleeps and would keep an expired token in use after it wakes.
	c.cachedJWTExpiresAt = now.Add(tokenLifetime).Round(0)
	return signedToken, c.keyID, nil
}

// checkRejectedKey marks err, the 401 in resp, as repeatable when this client's
// API key was accepted before, and drops the refused token so the next attempt
// signs a new one. Once the retries ran out, a 401 is final until another
// request succeeds, so a revoked key cannot slow down every item of a long run.
func (c *Client) checkRejectedKey(req *http.Request, resp *http.Response, err error) error {
	if resp.StatusCode != http.StatusUnauthorized || c.bearer != nil || !c.keyAccepted.Load() {
		return err
	}
	// After a redirect, the 401 says nothing about the request asc sent.
	if resp.Request != nil && resp.Request.Response != nil {
		return err
	}
	c.jwtMu.Lock()
	defer c.jwtMu.Unlock()
	if req.Header.Get("Authorization") == "Bearer "+c.cachedJWT {
		c.cachedJWT = ""
	}
	return &rejectedKeyError{client: c, err: err}
}

// GenerateJWT generates a JWT for ASC API authentication.
func GenerateJWT(keyID, issuerID string, privateKey *ecdsa.PrivateKey) (string, error) {
	return generateJWTForAudience(keyID, issuerID, privateKey, ascJWTAudience)
}

// GenerateEnterpriseJWT generates a JWT for Enterprise Program API authentication.
func GenerateEnterpriseJWT(keyID, issuerID string, privateKey *ecdsa.PrivateKey) (string, error) {
	return generateJWTForAudience(keyID, issuerID, privateKey, enterpriseJWTAudience)
}

func generateJWTForAudience(keyID, issuerID string, privateKey *ecdsa.PrivateKey, audience string) (string, error) {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return "", ErrMissingKeyID
	}
	issuerID = strings.TrimSpace(issuerID)

	now := time.Now()
	claims := jwt.RegisteredClaims{
		Audience:  jwt.ClaimStrings{audience},
		IssuedAt:  jwt.NewNumericDate(now.Add(-jwtIssuedAtSkew)),
		ExpiresAt: jwt.NewNumericDate(now.Add(tokenLifetime)),
	}
	if issuerID == "" {
		claims.Subject = "user"
	} else {
		claims.Issuer = issuerID
	}

	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["kid"] = keyID

	// Sign with the private key
	signedToken, err := token.SignedString(privateKey)
	if err != nil {
		return "", fmt.Errorf("failed to sign token: %w", err)
	}

	return signedToken, nil
}

type requestTimeoutKey struct{}

// WithRequestTimeout returns ctx with timeout applied to each request sent
// with it, whatever its method.
func WithRequestTimeout(ctx context.Context, timeout RequestContextFunc) context.Context {
	return context.WithValue(ctx, requestTimeoutKey{}, timeout)
}

// ApplyRequestTimeout bounds one request by the timeout set with
// WithRequestTimeout, if any.
func ApplyRequestTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if timeout, _ := ctx.Value(requestTimeoutKey{}).(RequestContextFunc); timeout != nil {
		return timeout(ctx)
	}
	return ctx, func() {}
}

// do performs an HTTP request and returns the response.
// GET/HEAD requests use retry logic for transient failures by default.
// Mutating requests are throttled and retried only when App Store Connect
// rejects them with 429, or with 401 for a key it accepted before; see
// isRateLimitRejection and rejectedKeyError.
func (c *Client) do(ctx context.Context, method, path string, body io.Reader) ([]byte, error) {
	if err := validateMutatingRequestTarget(method, path); err != nil {
		return nil, err
	}
	httpClient := c.httpClient
	if method == http.MethodGet && noRedirectReads(ctx) {
		httpClient = clientWithoutRedirects(httpClient)
	}
	return c.doWithHTTPClient(ctx, method, path, body, httpClient)
}

// doWithHTTPClient shares retry and rate-limit behavior after callers
// validate the request target.
func (c *Client) doWithHTTPClient(ctx context.Context, method, path string, body io.Reader, httpClient *http.Client) ([]byte, error) {
	ctx, cancel := ApplyRequestTimeout(ctx)
	defer cancel()
	request, err := c.replayableRequestWithHTTPClient(method, path, body, httpClient)
	if err != nil {
		return nil, err
	}

	if shouldRetryMethod(method) {
		retryOpts := ResolveRetryOptions()
		return WithRetry(ctx, func() ([]byte, error) {
			return request(ctx)
		}, retryOpts)
	}
	if shouldLimitMutatingMethod(method) {
		if ctx.Value(guardedMutationAttemptKey{}) != nil {
			return c.doWithMutatingRequestLimiter(ctx, method, path, request)
		}
		return c.doMutation(ctx, method, path, request, isRateLimitRejection)
	}

	return request(ctx)
}

type guardedMutationAttemptKey struct{}

type mutationDispatchObserverKey struct{}

// WithMutationDispatchObserver calls observe synchronously when a mutation is
// handed to the HTTP client, after request validation and authentication.
func WithMutationDispatchObserver(ctx context.Context, observe func()) context.Context {
	return context.WithValue(ctx, mutationDispatchObserverKey{}, observe)
}

type completeDispatchedMutationKey struct{}

// WithDispatchedMutationCompletion lets a mutation already handed to the HTTP
// client finish after ctx is canceled. Cancellation still stops slot waits,
// rate-limit cooldowns, and retries before the request is dispatched.
func WithDispatchedMutationCompletion(ctx context.Context) context.Context {
	return context.WithValue(ctx, completeDispatchedMutationKey{}, true)
}

// RetryGuardedMutation reruns a single mutation and its eligibility checks after
// a rate-limit rejection, or a 401 for a key accepted before. Each attempt must
// issue at most one write.
func RetryGuardedMutation[T any](ctx context.Context, attempt func(context.Context, bool) (T, error)) (T, error) {
	ctx = context.WithValue(ctx, guardedMutationAttemptKey{}, true)
	replay := false
	return withRetry(ctx, func() (T, error) {
		value, err := attempt(ctx, replay)
		replay = true
		return value, err
	}, ResolveRetryOptions(), func(err error) bool {
		return isRateLimitRejection(err) && !IsRetryBudgetExhausted(err) && !IsRetryDelayExceeded(err)
	})
}

// doAppBuildUploadsRead retries the app-scoped Build Upload API only after a
// separate app read proves that the parent exists. Apple returns the same 404
// shape for a transient build-upload propagation failure and a permanently
// invalid app ID, so status and error detail alone cannot classify it safely.
func (c *Client) doAppBuildUploadsRead(ctx context.Context, path string) ([]byte, error) {
	ctx, cancel := ApplyRequestTimeout(ctx)
	defer cancel()

	httpClient := c.httpClient
	if noRedirectReads(ctx) {
		httpClient = clientWithoutRedirects(httpClient)
	}

	request, err := c.replayableRequestWithHTTPClient(http.MethodGet, path, nil, httpClient)
	if err != nil {
		return nil, err
	}

	// The request path determines whether this is an app-scoped endpoint. A
	// top-level continuation URL must keep the normal detail-based
	// classification for missing upload resources.
	appID := appIDFromBuildUploadsPath(path)
	retryOpts := ResolveRetryOptions()
	appVerified := false
	return withRetry(ctx, func() ([]byte, error) {
		data, requestErr := request(ctx)
		if requestErr == nil || !isAppBuildUploadsNotFound(requestErr) {
			return data, requestErr
		}
		if appID == "" || retryOpts.MaxRetries == 0 {
			return nil, requestErr
		}
		if !appVerified {
			_, verifyErr := c.doOnce(ctx, http.MethodGet, fmt.Sprintf("/v1/apps/%s", appID), nil, httpClient)
			if verifyErr != nil {
				if IsNotFound(verifyErr) {
					return nil, requestErr
				}
				return nil, appBuildUploadsVerificationError(appID, verifyErr)
			}
			appVerified = true
		}
		return nil, &RetryableError{Err: requestErr}
	}, retryOpts, IsRetryable)
}

func appBuildUploadsVerificationError(appID string, err error) error {
	return fmt.Errorf("verify app %q before retrying build uploads: %w", appID, err)
}

// doIdempotentMutation performs an explicitly idempotent mutating request with
// the same transient-failure retry policy used by reads. Callers must only use
// this for operations whose exact payload can be safely replayed.
func (c *Client) doIdempotentMutation(ctx context.Context, method, path string, body io.Reader) ([]byte, error) {
	if err := validateMutatingRequestTarget(method, path); err != nil {
		return nil, err
	}
	ctx, cancel := ApplyRequestTimeout(ctx)
	defer cancel()

	request, err := c.replayableRequest(method, path, body)
	if err != nil {
		return nil, err
	}

	if !shouldLimitMutatingMethod(method) {
		return WithRetry(ctx, func() ([]byte, error) {
			return request(ctx)
		}, ResolveRetryOptions())
	}
	return c.doMutation(ctx, method, path, request, IsRetryable)
}

// doMutation sends a mutating request under the write concurrency limiter,
// replaying it while shouldRetry accepts the failure. Each attempt re-acquires
// a limiter slot so backoff never holds write capacity.
func (c *Client) doMutation(ctx context.Context, method, path string, request func(context.Context) ([]byte, error), shouldRetry func(error) bool) ([]byte, error) {
	return withRetry(ctx, func() ([]byte, error) {
		return c.doWithMutatingRequestLimiter(ctx, method, path, request)
	}, ResolveRetryOptions(), shouldRetry)
}

// replayableRequest buffers the request body so every attempt sends the
// identical payload from a fresh reader.
func (c *Client) replayableRequest(method, path string, body io.Reader) (func(context.Context) ([]byte, error), error) {
	return c.replayableRequestWithHTTPClient(method, path, body, c.httpClient)
}

func (c *Client) replayableRequestWithHTTPClient(method, path string, body io.Reader, httpClient *http.Client) (func(context.Context) ([]byte, error), error) {
	var bodyBytes []byte
	if body != nil {
		var err error
		remaining := -1
		switch reader := body.(type) {
		case *bytes.Reader:
			remaining = reader.Len()
		case *bytes.Buffer:
			remaining = reader.Len()
		case *strings.Reader:
			remaining = reader.Len()
		}
		if remaining >= 0 {
			// Keep a private replay snapshot, but avoid growing buffers when
			// these readers expose their exact remaining length.
			bodyBytes = make([]byte, remaining)
			_, err = io.ReadFull(body, bodyBytes)
		} else {
			bodyBytes, err = io.ReadAll(body)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read request body: %w", err)
		}
	}

	return func(requestCtx context.Context) ([]byte, error) {
		requestCtx = withSubmittedSecrets(requestCtx, bodyBytes)
		var reader io.Reader
		if bodyBytes != nil {
			reader = bytes.NewReader(bodyBytes)
		}
		return c.doOnce(requestCtx, method, path, reader, httpClient)
	}, nil
}

// isRateLimitRejection reports whether err is a 429 from App Store Connect.
// A 429 rejects the request before it is processed, so replaying the identical
// payload cannot apply a mutation twice. Every other retryable failure
// (transport errors, 408, 5xx) leaves the outcome of a write unknown and must
// not be replayed automatically.
func isRateLimitRejection(err error) bool {
	retryable, ok := errors.AsType[*RetryableError](err)
	if !ok {
		return false
	}
	return retryable.HTTPStatusCode() == http.StatusTooManyRequests
}

func (c *Client) doWithMutatingRequestLimiter(ctx context.Context, method, path string, request func(context.Context) ([]byte, error)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("wait for mutating request slot: %w", err)
	}
	if err := c.validateRequest(ctx, method, path); err != nil {
		return nil, err
	}

	requestTimeout, hasDeadline := requestTimeoutBudget(ctx)

	if err := c.waitForRateLimitCooldown(ctx); err != nil {
		return nil, err
	}

	// Ordinary writes take a default-limit slot first, then a slot under the
	// client-wide ceiling; bulk writes take only the ceiling slot. Bulk writes
	// never hold a default-limit slot, so the fixed acquisition order cannot
	// deadlock.
	if !usesBulkMutatingRequestLimit(ctx) {
		release, err := acquireMutatingRequestSlot(ctx, c.getMutatingRequestLimiter())
		if err != nil {
			return nil, err
		}
		defer release()
	}
	release, err := acquireMutatingRequestSlot(ctx, c.getBulkMutatingRequestLimiter())
	if err != nil {
		return nil, err
	}
	defer release()

	requestCtx, cancel := deriveMutatingRequestContext(ctx, requestTimeout, hasDeadline)
	defer cancel()
	return request(requestCtx)
}

func acquireMutatingRequestSlot(ctx context.Context, limiter chan struct{}) (func(), error) {
	select {
	case limiter <- struct{}{}:
		release := func() { <-limiter }
		if err := ctx.Err(); err != nil {
			release()
			return nil, fmt.Errorf("wait for mutating request slot: %w", err)
		}
		return release, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for mutating request slot: %w", ctx.Err())
	}
}

func requestTimeoutBudget(ctx context.Context) (time.Duration, bool) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0, false
	}
	return time.Until(deadline), true
}

func deriveMutatingRequestContext(ctx context.Context, requestTimeout time.Duration, hasDeadline bool) (context.Context, context.CancelFunc) {
	// Preserve context values, but give queued writes a fresh timeout budget once they acquire a slot.
	base := context.WithoutCancel(ctx)

	var (
		requestCtx context.Context
		cancel     context.CancelFunc
	)
	if hasDeadline {
		requestCtx, cancel = context.WithTimeout(base, requestTimeout)
	} else {
		requestCtx, cancel = context.WithCancel(base)
	}

	var (
		dispatchMu sync.Mutex
		dispatched bool
	)
	if ctx.Value(completeDispatchedMutationKey{}) != nil {
		observe, _ := ctx.Value(mutationDispatchObserverKey{}).(func())
		requestCtx = WithMutationDispatchObserver(requestCtx, func() {
			dispatchMu.Lock()
			if errors.Is(ctx.Err(), context.Canceled) {
				dispatchMu.Unlock()
				cancel()
				return
			}
			dispatched = true
			dispatchMu.Unlock()
			if observe != nil {
				observe()
			}
		})
	}
	stop := context.AfterFunc(ctx, func() {
		dispatchMu.Lock()
		defer dispatchMu.Unlock()
		if errors.Is(ctx.Err(), context.Canceled) && !dispatched {
			cancel()
		}
	})
	return requestCtx, func() {
		stop()
		cancel()
	}
}

func (c *Client) doOnce(ctx context.Context, method, path string, body io.Reader, httpClient *http.Client) ([]byte, error) {
	if err := c.validateRequest(ctx, method, path); err != nil {
		return nil, err
	}
	if err := c.waitForRateLimitCooldown(ctx); err != nil {
		return nil, err
	}

	start := time.Now()
	debugSettings := resolveDebugSettings()

	req, keyID, err := c.newRequest(ctx, method, path, body)
	if err != nil {
		return nil, err
	}

	if debugSettings.verboseHTTP {
		debugLogger.Info(
			"→ HTTP Request",
			"method", method,
			"url", sanitizeURLForLog(req.URL.String()),
			"content-type", req.Header.Get("Content-Type"),
			"authorization", sanitizeAuthHeader(req.Header.Get("Authorization")),
		)
	}

	var writeSent atomic.Bool
	if shouldLimitMutatingMethod(method) {
		if observe, ok := ctx.Value(mutationDispatchObserverKey{}).(func()); ok && observe != nil {
			observe()
		}
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
			WroteHeaders: func() { writeSent.Store(true) },
		}))
	}
	resp, err := httpClient.Do(req)
	elapsed := time.Since(start)

	if err != nil {
		err = redactRequestURL(err)
		if message := redactSubmittedSecret(ctx, err.Error()); message != err.Error() {
			err = &submittedSecretRedactedError{message: message, cause: err}
		}
		if debugSettings.verboseHTTP {
			debugLogger.Info(
				"← HTTP Error",
				"error", err.Error(),
				"elapsed", elapsed.String(),
			)
		}
		requestErr := fmt.Errorf("request failed: %w", err)
		if writeSent.Load() {
			requestErr = &unansweredWriteError{err: requestErr}
		}
		if isTransientTransportError(err) {
			return nil, &RetryableError{Err: requestErr}
		}
		return nil, requestErr
	}
	defer resp.Body.Close()
	observeRequestStatus(ctx, resp.StatusCode)
	rateLimit := resp.Header.Get("X-Rate-Limit")
	_ = ratebudget.Record(keyID, rateLimit, time.Now())

	if debugSettings.verboseHTTP {
		debugLogger.Info(
			"← HTTP Response",
			"status", resp.StatusCode,
			"elapsed", elapsed.String(),
			"content-type", resp.Header.Get("Content-Type"),
			"content-length", resp.Header.Get("Content-Length"),
			"x-rate-limit", rateLimit,
		)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := readErrorBody(resp.Body)

		if isRetryableHTTPStatus(resp.StatusCode) {
			retryAfter := parseRetryAfterHeader(resp.Header.Get("Retry-After"))
			if resp.StatusCode == http.StatusTooManyRequests {
				c.recordRateLimitCooldown(retryAfter)
			}
			statusErr := buildRetryableError(resp.StatusCode, retryAfter, respBody)
			statusErr.apiErr.recordRequest(resp)
			statusErr.apiErr.redactSubmittedSecret(ctx)
			statusErr.message = redactSubmittedSecret(ctx, statusErr.message)
			appendRateLimitHint(statusErr, resp.StatusCode, retryAfter, rateLimit)
			return nil, &RetryableError{
				Err:        statusErr,
				RetryAfter: retryAfter,
			}
		}

		if err := c.parseAuthenticatedResponseError(respBody, resp); err != nil {
			if apiErr, ok := errors.AsType[*APIError](err); ok {
				apiErr.redactSubmittedSecret(ctx)
			}
			if isIntermittentBuildUploadsNotFound(method, path, err) {
				// No Retry-After accompanies the flake; the shared exponential
				// backoff (1s/2s/4s by default) and retry budget apply.
				return nil, &RetryableError{Err: err}
			}
			return nil, c.checkRejectedKey(req, resp, err)
		}
		return nil, fmt.Errorf("API request failed with status %d", resp.StatusCode)
	}

	c.keyAccepted.Store(true)
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		readErr := &responseBodyReadError{err: err, write: shouldLimitMutatingMethod(method)}
		if isTransientTransportError(err) {
			return nil, &RetryableError{Err: readErr}
		}
		return nil, readErr
	}
	return data, nil
}

// IsTransientTransportError reports whether a transport failure is worth
// retrying, such as a reset connection or a network timeout.
func IsTransientTransportError(err error) bool {
	return isTransientTransportError(err)
}

func isTransientTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.Temporary() {
		return true
	}

	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) {
		return true
	}

	transportErr := err
	// A sanitized error hides the text of the transport error it wraps.
	for {
		sanitized, ok := errors.AsType[*urlsanitize.TransportError](transportErr)
		if !ok || sanitized.Err == nil {
			break
		}
		transportErr = sanitized.Err
	}
	if urlErr, ok := errors.AsType[*url.Error](transportErr); ok && urlErr.Err != nil {
		transportErr = urlErr.Err
	}
	return isTransientHTTPTransportMessage(transportErr.Error())
}

func isTransientHTTPTransportMessage(msg string) bool {
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "http: server closed idle connection") ||
		strings.Contains(msg, "http2: server sent GOAWAY") ||
		strings.Contains(msg, "http2: client connection lost") ||
		strings.Contains(msg, "http2: transport received Server's graceful shutdown GOAWAY") {
		return true
	}
	if strings.Contains(msg, "stream error:") &&
		(strings.Contains(msg, "INTERNAL_ERROR") ||
			strings.Contains(msg, "REFUSED_STREAM") ||
			strings.Contains(msg, "ENHANCE_YOUR_CALM")) {
		return true
	}
	return false
}

func isRetryableHTTPStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// isBuildUploadsPath reports whether path targets the top-level Build Upload
// API family (/v1/buildUploads and /v1/buildUploadFiles).
// Apple intermittently answers reads on these endpoints with 404 NOT_FOUND for
// resources that exist (fastlane/fastlane#29908), so reads there are allowed
// a bounded retry that no other 404 receives. Full next-page URLs are matched
// on their path component.
func isBuildUploadsPath(path string) bool {
	segments := apiPathSegments(path)
	if len(segments) < 2 || segments[0] != "v1" {
		return false
	}
	switch segments[1] {
	case "buildUploads", "buildUploadFiles":
		return true
	}
	return false
}

// isIntermittentBuildUploadsNotFound reports whether err is the 404 NOT_FOUND
// flake Apple emits on Build Upload API reads: the app relationship is
// reported missing for an app that exists. Only reads are eligible, and only
// when the missing resource is the app. The detail on /v1/buildUploads* and
// /v1/buildUploadFiles* must name resource type 'apps'; a genuinely missing
// upload or file id ("no resource of type 'buildUploads'") and all app-scoped
// 404s are surfaced unchanged without consuming the retry budget.
func isIntermittentBuildUploadsNotFound(method, path string, err error) bool {
	if !shouldRetryMethod(method) || !isBuildUploadsPath(path) {
		return false
	}
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr.StatusCode != http.StatusNotFound || !strings.EqualFold(apiErr.Code, "NOT_FOUND") {
		return false
	}
	return notFoundNamesAppResource(apiErr)
}

func isAppBuildUploadsNotFound(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && apiErr.StatusCode == http.StatusNotFound && strings.EqualFold(apiErr.Code, "NOT_FOUND")
}

func appIDFromBuildUploadsPath(path string) string {
	segments := apiPathSegments(path)
	if len(segments) == 4 && segments[0] == "v1" && segments[1] == "apps" && segments[3] == "buildUploads" {
		return strings.TrimSpace(segments[2])
	}
	if len(segments) == 5 && segments[0] == "v1" && segments[1] == "apps" && segments[3] == "relationships" && segments[4] == "buildUploads" {
		return strings.TrimSpace(segments[2])
	}
	return ""
}

// notFoundNamesAppResource reports whether a NOT_FOUND detail names the apps
// resource type, e.g. "There is no resource of type 'apps' with id '123'".
func notFoundNamesAppResource(apiErr *APIError) bool {
	return appResourceNotFoundDetail.MatchString(apiErr.Detail)
}

var appResourceNotFoundDetail = &lazyregexp.Regexp{Expr: `(?i)resource of type ['"‘’“”]?apps['"‘’“”]?(?:\s|$)`}

// apiPathSegments returns the path segments of an API path or absolute URL,
// without the query string.
func apiPathSegments(path string) []string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		parsed, err := url.Parse(path)
		if err != nil {
			return nil
		}
		path = parsed.Path
	}
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	return strings.Split(strings.Trim(path, "/"), "/")
}

// sanitizeAuthHeader redacts the JWT token from Authorization header for logging.
func sanitizeAuthHeader(value string) string {
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "Bearer ") {
		return "Bearer [REDACTED]"
	}
	return "[REDACTED]"
}

func sanitizeURLForLog(rawURL string) string {
	return urlsanitize.SanitizeURLForLog(rawURL, signedQueryKeys, sensitiveQueryKeys)
}

// redactRequestURL removes sensitive query values from the URL that net/http
// adds to a transport error, and keeps the cause.
func redactRequestURL(err error) error {
	urlErr, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}
	return &url.Error{Op: urlErr.Op, URL: sanitizeURLForLog(urlErr.URL), Err: urlErr.Err}
}

func shouldRetryMethod(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead:
		return true
	default:
		return false
	}
}

func shouldLimitMutatingMethod(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

const shortTermRateLimitHint = "wait before retrying, or raise ASC_MAX_RETRIES or ASC_BASE_DELAY so asc backs off longer; --retry-log shows each retry"

func appendRateLimitHint(statusErr *retryableStatusError, statusCode int, retryAfter time.Duration, rateLimit string) {
	if statusCode != http.StatusTooManyRequests {
		return
	}
	if limit, remaining, ok := ratebudget.Parse(rateLimit); ok && remaining == 0 {
		statusErr.hourlyLimitUsedUp = true
		statusErr.message += fmt.Sprintf(" (hourly request limit of %d is used up; every asc process using this API key shares it, so stop parallel asc calls and wait before retrying, as requests free up over the next hour; run `asc quota` to see the remaining budget)", limit)
	} else if retryAfter > 0 {
		statusErr.message += " (wait at least that long before retrying)"
	} else {
		statusErr.message += " (" + shortTermRateLimitHint + ")"
	}
}

func buildRetryableError(statusCode int, retryAfter time.Duration, respBody []byte) *retryableStatusError {
	return buildRetryableErrorWithSource(statusCode, retryAfter, respBody, "App Store Connect")
}

func buildRetryableErrorWithSource(statusCode int, retryAfter time.Duration, respBody []byte, source string) *retryableStatusError {
	base := "API request failed"
	switch statusCode {
	case http.StatusRequestTimeout:
		base = fmt.Sprintf("%s request timeout", source)
	case http.StatusTooManyRequests:
		base = fmt.Sprintf("rate limited by %s", source)
	case http.StatusInternalServerError:
		base = fmt.Sprintf("%s internal server error", source)
	case http.StatusBadGateway:
		base = fmt.Sprintf("%s bad gateway", source)
	case http.StatusServiceUnavailable:
		base = fmt.Sprintf("%s service unavailable", source)
	case http.StatusGatewayTimeout:
		base = fmt.Sprintf("%s gateway timeout", source)
	}

	message := fmt.Sprintf("%s (status %d)", base, statusCode)
	var apiErr *APIError
	if len(respBody) > 0 {
		if parsed, ok := errors.AsType[*APIError](ParseErrorWithStatus(respBody, statusCode)); ok {
			apiErr = parsed
			message = fmt.Sprintf("%s: %s", message, parsed)
		}
	}
	if apiErr == nil {
		apiErr = &APIError{
			Code:       apiErrorCodeFromStatus(statusCode),
			Title:      base,
			StatusCode: statusCode,
		}
	}
	if retryAfter > 0 {
		message = fmt.Sprintf("%s (retry after %s)", message, retryAfter)
	}
	return &retryableStatusError{message: message, apiErr: apiErr}
}

// retryableStatusError keeps the human-readable retry message while exposing
// the parsed *APIError (and its HTTP status code) through Unwrap, so that
// errors.Is/errors.As and exit-code mapping still observe the underlying
// HTTP status after retries are exhausted.
type retryableStatusError struct {
	message string
	apiErr  *APIError
	// hourlyLimitUsedUp marks a 429 sent after the API key's hourly request
	// budget ran out. Requests free up over the next hour, so backing off for
	// seconds only sends more rejected requests.
	hourlyLimitUsedUp bool
}

// IsHourlyLimitUsedUp reports whether err is a 429 sent after the API key's
// hourly request limit was used up. Retrying it cannot succeed within the
// hour, so recovery loops must treat it as terminal.
func IsHourlyLimitUsedUp(err error) bool {
	return isHourlyLimitUsedUp(err)
}

func isHourlyLimitUsedUp(err error) bool {
	statusErr, ok := errors.AsType[*retryableStatusError](err)
	return ok && statusErr.hourlyLimitUsedUp
}

func (e *retryableStatusError) Error() string {
	return e.message
}

func (e *retryableStatusError) Unwrap() error {
	return e.apiErr
}

// parseRetryAfterHeader parses the Retry-After header value.
// Supports seconds (e.g., "60") or HTTP-date format (RFC1123, RFC850, ANSIC).
func parseRetryAfterHeader(value string) time.Duration {
	if value = strings.TrimSpace(value); value == "" {
		return 0
	}

	// Try to parse as seconds first
	const maxRetryAfterDuration = time.Duration(1<<63 - 1)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds > 0 {
			if seconds > int64(maxRetryAfterDuration/time.Second) {
				return maxRetryAfterDuration
			}
			return time.Duration(seconds) * time.Second
		}
	} else if isPositiveDecimal(value) {
		// ParseInt reports ErrRange for values above MaxInt64. ParseUint still
		// accepts the portion that fits in uint64; values beyond that range
		// report ErrRange there as well. Both cases are an unambiguously huge
		// positive delay and must saturate instead of falling back to backoff.
		if _, unsignedErr := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 64); unsignedErr == nil {
			return maxRetryAfterDuration
		} else {
			var numberErr *strconv.NumError
			if errors.As(unsignedErr, &numberErr) && errors.Is(numberErr.Err, strconv.ErrRange) {
				return maxRetryAfterDuration
			}
		}
	}

	// Try to parse as HTTP-date (try multiple formats)
	formats := []string{
		http.TimeFormat, // RFC1123: "Mon, 02 Jan 2006 15:04:05 GMT"
		time.RFC850,     // RFC850: "Monday, 02-Jan-06 15:04:05 MST"
		time.ANSIC,      // ANSIC: "Mon Jan _2 15:04:05 2006"
	}
	for _, format := range formats {
		if t, err := time.Parse(format, value); err == nil {
			delay := time.Until(t)
			if delay > 0 {
				return delay
			}
		}
	}

	return 0
}

func isPositiveDecimal(value string) bool {
	value = strings.TrimPrefix(value, "+")
	if value == "" {
		return false
	}
	positive := false
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
		positive = positive || value[i] != '0'
	}
	return positive
}

// validateNextURL validates that a pagination URL is safe to use.
// It ensures relative cursors stay rooted at "/" and absolute URLs are HTTPS
// on an API host without userinfo or fragments.
func validateNextURL(nextURL string) error {
	if nextURL == "" {
		return nil
	}

	if !strings.HasPrefix(nextURL, "http://") && !strings.HasPrefix(nextURL, "https://") {
		if !strings.HasPrefix(nextURL, "/") || strings.HasPrefix(nextURL, "//") {
			return fmt.Errorf("rejected relative pagination URL %q (must start with '/')", nextURL)
		}
		parsedRel, err := url.Parse(nextURL)
		if err != nil {
			return fmt.Errorf("invalid pagination URL: %w", err)
		}
		if parsedRel.User != nil {
			return fmt.Errorf("rejected pagination URL containing userinfo")
		}
		if parsedRel.Fragment != "" || parsedRel.RawFragment != "" {
			return fmt.Errorf("rejected pagination URL containing fragment")
		}
		return nil
	}

	// Parse the URL and compare hosts
	parsedURL, err := url.Parse(nextURL)
	if err != nil {
		return fmt.Errorf("invalid pagination URL: %w", err)
	}
	if parsedURL.User != nil {
		return fmt.Errorf("rejected pagination URL containing userinfo")
	}
	if parsedURL.Fragment != "" || parsedURL.RawFragment != "" {
		return fmt.Errorf("rejected pagination URL containing fragment")
	}

	if !IsAPIHost(parsedURL.Host) {
		return fmt.Errorf("rejected pagination URL from untrusted host %q (expected %q)", parsedURL.Host, ascAPIHost)
	}

	// Require HTTPS for authentication endpoints
	if parsedURL.Scheme != "https" {
		return fmt.Errorf("rejected pagination URL with insecure scheme %q (expected https)", parsedURL.Scheme)
	}

	return nil
}

// allowedAnalyticsHosts contains the allowed host suffixes for analytics report downloads.
// Analytics reports are typically hosted on Apple-owned domains/CDNs.
// Based on Apple's enterprise network documentation and App Store Connect API behavior.
// Using suffix matching to allow subdomains (e.g., *.mzstatic.com).
var allowedAnalyticsHosts = []string{
	// Apple domains (allow subdomains)
	"itunes.apple.com",
	"apps.apple.com",
	"apple.com",
	"mzstatic.com",  // Apple static content CDN
	"cdn-apple.com", // Apple CDN
}

// allowedAnalyticsCDNHosts contains CDN host suffixes that require signed URLs.
// These hosts are used by Apple for analytics report delivery via presigned URLs.
var allowedAnalyticsCDNHosts = []string{
	"cloudfront.net",   // AWS CloudFront
	"amazonaws.com",    // AWS S3
	"s3.amazonaws.com", // AWS S3
	"azureedge.net",    // Azure CDN
}

var signedQueryKeys = urlsanitize.CopyKeySet(urlsanitize.DefaultSignedQueryKeys)

var sensitiveQueryKeys = urlsanitize.CopyKeySet(urlsanitize.DefaultSensitiveQueryKeys)

// isAllowedAnalyticsHost checks if the host matches any allowed host suffix.
func isAllowedAnalyticsHost(host string) bool {
	for _, allowed := range allowedAnalyticsHosts {
		// Exact match or suffix match (for subdomains)
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

// isAllowedAnalyticsCDNHost checks if the host matches any CDN host suffix.
func isAllowedAnalyticsCDNHost(host string) bool {
	for _, allowed := range allowedAnalyticsCDNHosts {
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

func hasSignedQuery(values url.Values) bool {
	return urlsanitize.HasSignedQuery(values, signedQueryKeys)
}

// validateAnalyticsDownloadURL validates that an analytics download URL is safe.
// It requires HTTPS and allows only trusted hosts, with signed URLs for CDNs.
func validateAnalyticsDownloadURL(downloadURL string) error {
	if downloadURL == "" {
		return fmt.Errorf("empty analytics download URL")
	}

	parsedURL, err := url.Parse(downloadURL)
	if err != nil {
		// url.Error repeats the whole URL, so the cause is dropped.
		return errors.New("invalid analytics download URL")
	}

	// Require HTTPS for all analytics downloads
	if parsedURL.Scheme != "https" {
		return fmt.Errorf("rejected analytics download URL with insecure scheme %q (expected https)", parsedURL.Scheme)
	}

	host := strings.ToLower(parsedURL.Hostname())
	// Check against allowed hosts (with subdomain support)
	if isAllowedAnalyticsHost(host) {
		return nil
	}
	if isAllowedAnalyticsCDNHost(host) {
		if !hasSignedQuery(parsedURL.Query()) {
			return fmt.Errorf("rejected analytics download URL from CDN host %q without signed query", parsedURL.Host)
		}
		return nil
	}
	if host == "" {
		return fmt.Errorf("rejected analytics download URL with empty host")
	}
	return &UntrustedAnalyticsHostError{Host: parsedURL.Host}
}

// UntrustedAnalyticsHostError reports an analytics download URL on a host
// outside the allowlist. It names the host only, never the signed URL.
type UntrustedAnalyticsHostError struct {
	Host string
}

func (e *UntrustedAnalyticsHostError) Error() string {
	return fmt.Sprintf("rejected analytics download URL from untrusted host %q", e.Host)
}

func (c *Client) doStream(ctx context.Context, path string, accept string) (*http.Response, error) {
	ctx, cancel := ApplyRequestTimeout(ctx)
	resp, err := WithRetry(ctx, func() (*http.Response, error) {
		return c.doStreamOnce(ctx, path, accept)
	}, ResolveRetryOptions())
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &streamingResponseBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

func (c *Client) doStreamOnce(ctx context.Context, path string, accept string) (*http.Response, error) {
	if err := c.validateRequest(ctx, http.MethodGet, path); err != nil {
		return nil, err
	}
	if err := c.waitForRateLimitCooldown(ctx); err != nil {
		return nil, err
	}
	req, keyID, err := c.newRequest(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(accept) != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := doStreamingRequest(c.httpClient, req)
	if err != nil {
		err = redactRequestURL(err)
		requestErr := fmt.Errorf("request failed: %w", err)
		if isTransientTransportError(err) {
			return nil, &RetryableError{Err: requestErr}
		}
		return nil, requestErr
	}
	_ = ratebudget.Record(keyID, resp.Header.Get("X-Rate-Limit"), time.Now())
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := readErrorBody(resp.Body)
		_ = resp.Body.Close()
		if isRetryableHTTPStatus(resp.StatusCode) {
			retryAfter := parseRetryAfterHeader(resp.Header.Get("Retry-After"))
			if resp.StatusCode == http.StatusTooManyRequests {
				c.recordRateLimitCooldown(retryAfter)
			}
			statusErr := buildRetryableError(resp.StatusCode, retryAfter, respBody)
			statusErr.apiErr.recordRequest(resp)
			appendRateLimitHint(statusErr, resp.StatusCode, retryAfter, resp.Header.Get("X-Rate-Limit"))
			return nil, &RetryableError{Err: statusErr, RetryAfter: retryAfter}
		}
		if err := c.parseAuthenticatedResponseError(respBody, resp); err != nil {
			return nil, c.checkRejectedKey(req, resp, err)
		}
		return nil, fmt.Errorf("API request failed with status %d", resp.StatusCode)
	}
	c.keyAccepted.Store(true)
	return resp, nil
}

func (c *Client) doStreamNoAuth(ctx context.Context, rawURL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, newSanitizedNoAuthStreamError("create download request", rawURL, err)
	}
	if strings.TrimSpace(accept) != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := doStreamingRequest(clientWithoutRedirects(c.httpClient), req)
	if err != nil {
		return nil, newSanitizedNoAuthStreamError("download request", rawURL, err)
	}
	// The request asks for the whole file, so 206 Partial Content is incomplete.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || resp.StatusCode == http.StatusPartialContent {
		_ = resp.Body.Close()
		// Presigned-CDN error bodies are untrusted and can echo the requested
		// capability. The status code is sufficient diagnostic context here.
		return nil, DownloadResponseError(resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	return resp, nil
}

func newSanitizedNoAuthStreamError(operation, rawURL string, err error) error {
	return urlsanitize.NewTransportError(operation, urlsanitize.RedactURLForError(rawURL), err)
}

// BuildRequestBody builds a JSON request body
func BuildRequestBody(data any) (io.Reader, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	if err := enc.Encode(data); err != nil {
		return nil, fmt.Errorf("failed to encode request: %w", err)
	}
	return &buf, nil
}

func (c *Client) parseAuthenticatedResponseError(body []byte, resp *http.Response) error {
	err := ParseErrorWithStatus(body, resp.StatusCode)
	if apiErr, ok := errors.AsType[*APIError](err); ok {
		apiErr.recordRequest(resp)
	}
	if resp.StatusCode != http.StatusUnauthorized || c.bearer == nil {
		return err
	}
	// A redirect can drop the Authorization header before the final response.
	if resp.Request != nil && !strings.HasPrefix(resp.Request.Header.Get("Authorization"), "Bearer ") {
		return err
	}
	if apiErr, ok := errors.AsType[*APIError](err); ok {
		apiErr.bearerTokenRejected = true
	}
	return err
}

// ParseErrorWithStatus parses an error response and includes the HTTP status code
func ParseErrorWithStatus(body []byte, statusCode int) error {
	var errResp struct {
		Errors []struct {
			Code   string          `json:"code"`
			Title  string          `json:"title"`
			Detail string          `json:"detail"`
			Meta   json.RawMessage `json:"meta"`
			Source struct {
				Pointer string `json:"pointer"`
			} `json:"source"`
		} `json:"errors"`
	}

	if err := json.Unmarshal(body, &errResp); err == nil && len(errResp.Errors) > 0 {
		var associatedErrors map[string][]APIAssociatedError
		allCodes := make([]string, 0, len(errResp.Errors))
		allDetails := make([]string, 0, len(errResp.Errors))
		entries := make([]APIErrorEntry, 0, len(errResp.Errors))
		for _, entry := range errResp.Errors {
			associatedErrors = mergeAssociatedErrors(associatedErrors, parseAssociatedErrors(entry.Meta))
			if code := strings.TrimSpace(entry.Code); code != "" {
				allCodes = append(allCodes, code)
			}
			allDetails = append(allDetails, entry.Detail)
			entries = append(entries, APIErrorEntry{Code: strings.TrimSpace(entry.Code), Title: entry.Title, Detail: entry.Detail, Pointer: strings.TrimSpace(entry.Source.Pointer)})
		}
		return &APIError{
			Code:             errResp.Errors[0].Code,
			Title:            errResp.Errors[0].Title,
			Detail:           errResp.Errors[0].Detail,
			StatusCode:       statusCode,
			AssociatedErrors: associatedErrors,
			AllCodes:         allCodes,
			AllDetails:       allDetails,
			Entries:          entries,
			Remediation:      remediationForAPIError(errResp.Errors[0].Code),
		}
	}

	// Sanitize the error body to prevent information disclosure
	sanitized := sanitizeErrorBody(body)
	if strings.TrimSpace(sanitized) == "" {
		sanitized = "unknown error"
		if statusCode > 0 {
			sanitized = fmt.Sprintf("unknown error (status %d)", statusCode)
		}
	}

	return &APIError{
		Code:       apiErrorCodeFromStatus(statusCode),
		Title:      "API request failed",
		Detail:     sanitized,
		StatusCode: statusCode,
	}
}

// mergeAssociatedErrors adds the associated errors of a later entry, which can
// repeat those of an earlier one.
func mergeAssociatedErrors(all, more map[string][]APIAssociatedError) map[string][]APIAssociatedError {
	if all == nil {
		return more
	}
	for resource, entries := range more {
		for _, entry := range entries {
			if !slices.Contains(all[resource], entry) {
				all[resource] = append(all[resource], entry)
			}
		}
	}
	return all
}

func parseAssociatedErrors(metaRaw json.RawMessage) map[string][]APIAssociatedError {
	if len(metaRaw) == 0 {
		return nil
	}

	var meta map[string]json.RawMessage
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		return nil
	}

	associatedRaw, ok := meta["associatedErrors"]
	if !ok {
		return nil
	}

	var associatedByResourceRaw map[string]json.RawMessage
	if err := json.Unmarshal(associatedRaw, &associatedByResourceRaw); err != nil {
		return nil
	}

	associatedByResource := make(map[string][]APIAssociatedError)
	for resource, entriesRaw := range associatedByResourceRaw {
		var rawEntries []json.RawMessage
		if err := json.Unmarshal(entriesRaw, &rawEntries); err != nil {
			continue
		}

		entries := make([]APIAssociatedError, 0, len(rawEntries))
		for _, rawEntry := range rawEntries {
			var parsed struct {
				Code   string `json:"code"`
				Title  string `json:"title"`
				Detail string `json:"detail"`
				Source struct {
					Pointer string `json:"pointer"`
				} `json:"source"`
			}
			if err := json.Unmarshal(rawEntry, &parsed); err != nil {
				continue
			}
			if strings.TrimSpace(parsed.Code+parsed.Title+parsed.Detail) == "" {
				continue
			}
			entries = append(entries, APIAssociatedError{
				Code:    parsed.Code,
				Title:   parsed.Title,
				Detail:  parsed.Detail,
				Pointer: parsed.Source.Pointer,
			})
		}

		if len(entries) > 0 {
			associatedByResource[resource] = entries
		}
	}

	if len(associatedByResource) == 0 {
		return nil
	}
	return associatedByResource
}

func apiErrorCodeFromStatus(statusCode int) string {
	switch statusCode {
	case http.StatusBadRequest:
		return "BAD_REQUEST"
	case http.StatusUnauthorized:
		return "UNAUTHORIZED"
	case http.StatusForbidden:
		return "FORBIDDEN"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "CONFLICT"
	default:
		return ""
	}
}

// maxErrorBodyBytes is far above any App Store Connect error document.
const maxErrorBodyBytes = 4 << 20

// readErrorBody reads an error response up to maxErrorBodyBytes, so a broken
// server or proxy cannot exhaust memory.
func readErrorBody(body io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(body, maxErrorBodyBytes))
}

// sanitizeErrorBody limits length on UTF-8 rune boundaries and removes
// terminal escape sequences and unsafe controls from remote error bodies.
func sanitizeErrorBody(body []byte) string {
	const maxBytes = 200
	trimmed := strings.TrimSpace(SanitizeTerminalText(string(body)))
	if len(trimmed) <= maxBytes {
		return trimmed
	}
	cut := 0
	for i, r := range trimmed {
		runeLen := utf8.RuneLen(r)
		if runeLen < 0 {
			runeLen = 1
		}
		if i+runeLen > maxBytes {
			break
		}
		cut = i + runeLen
	}
	return strings.TrimSpace(trimmed[:cut])
}

// validateAPIPath checks a relative API path for dangerous characters that
// could indicate a hallucinated or malicious resource ID. Full URLs (pagination
// cursors) are skipped — they are validated separately by validateNextURL.
//
// The check operates on path segments only (before any query string) and rejects:
//   - control characters (< 0x20, DEL)
//   - pre-encoded percent sequences (%) that would cause double-encoding
//   - fragment markers (#) that truncate the URL
//   - backslashes that may be misinterpreted across platforms
//   - path traversal segments (.. or empty segments //)
func validateAPIPath(path string) error {
	if path == "" {
		return nil
	}
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return nil
	}
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("API path must start with '/': %q", path)
	}

	pathOnly := path
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		pathOnly = path[:idx]
	}

	for _, r := range pathOnly {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("API path contains control character: %q", path)
		}
	}

	if strings.ContainsAny(pathOnly, "#%\\") {
		return fmt.Errorf("API path contains unsafe character (#, %%, or \\): %q", path)
	}

	if strings.Contains(pathOnly, "//") {
		return fmt.Errorf("API path contains empty segment (//): %q", path)
	}

	for _, segment := range strings.Split(pathOnly, "/") {
		if segment == ".." {
			return fmt.Errorf("API path contains traversal segment: %q", path)
		}
	}

	return nil
}

// IsNotFound checks if the error is a "not found" error
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// IsUnauthorized checks if the error is an "unauthorized" error
func IsUnauthorized(err error) bool {
	return errors.Is(err, ErrUnauthorized)
}
