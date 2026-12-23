package appleads

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

const (
	tokenURL         = "https://appleid.apple.com/auth/oauth2/token"
	tokenScope       = "searchadsorg"
	clientSecretTTL  = 10 * time.Minute
	tokenRefreshSkew = 30 * time.Second
	// jwtIssuedAtSkew backdates the issued-at claim so a client clock running
	// ahead of Apple's does not produce a secret rejected as issued in the future.
	jwtIssuedAtSkew = 60 * time.Second
	// maxClientSecretSpan is Apple's cap on how far a client secret may expire
	// past its issued-at claim.
	maxClientSecretSpan = 180 * 24 * time.Hour
	clientSecretAud     = "https://appleid.apple.com"
	grantClientCreds    = "client_credentials"
)

// ErrOAuthCredentialsRejected reports that Apple's OAuth token endpoint
// rejected the configured Apple Ads client credentials.
var ErrOAuthCredentialsRejected = errors.New("apple ads rejected the OAuth client credentials")

// Credentials contains resolved Apple Ads authentication inputs.
type Credentials struct {
	ClientID       string
	TeamID         string
	KeyID          string
	PrivateKeyPath string
	PrivateKeyPEM  string
	AccessToken    string
	OrgID          string
	AdAccountID    string
	Profile        string
}

type tokenCache struct {
	accessToken string
	expiresAt   time.Time
}

type terminalTokenError struct {
	msg        string
	causes     []error
	retryAfter time.Duration
}

func (e *terminalTokenError) Error() string {
	return e.msg
}

func (e *terminalTokenError) Unwrap() []error {
	return e.causes
}

// RetryAfterDelay reports how long the token endpoint asked the caller to wait.
func (e *terminalTokenError) RetryAfterDelay() time.Duration {
	return e.retryAfter
}

func stripRetryableError(err error) error {
	if err == nil || !asc.IsRetryable(err) {
		return err
	}
	var retryable *asc.RetryableError
	var cause error
	if errors.As(err, &retryable) {
		cause = retryable.Err
		for errors.As(cause, &retryable) {
			cause = retryable.Err
		}
	}
	causes := make([]error, 0, 2)
	if errors.Is(err, context.Canceled) {
		causes = append(causes, context.Canceled)
	} else if errors.Is(err, context.DeadlineExceeded) {
		causes = append(causes, context.DeadlineExceeded)
	}
	if cause != nil {
		causes = append(causes, cause)
	}
	return &terminalTokenError{
		msg:        err.Error(),
		causes:     causes,
		retryAfter: asc.GetRetryAfter(err),
	}
}

// tokenFlight is an in-progress token refresh that concurrent callers join.
type tokenFlight struct {
	done  chan struct{}
	token string
	err   error
	// abandoned reports that the refresh ended because of its initiator's
	// context or deadline; waiters retry with their own contexts instead.
	abandoned bool
}

func (c *Client) bearerToken(ctx context.Context) (string, error) {
	if strings.TrimSpace(c.credentials.AccessToken) != "" {
		return strings.TrimSpace(c.credentials.AccessToken), nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		c.tokenMu.Lock()
		if c.token.accessToken != "" && c.now().Before(c.token.expiresAt.Add(-tokenRefreshSkew)) {
			token := c.token.accessToken
			c.tokenMu.Unlock()
			return token, nil
		}
		flight := c.tokenFlight
		if flight == nil {
			if wait := c.tokenRetryAt.Sub(c.now()); wait > 0 {
				retryErr := c.tokenRetryErr
				c.tokenMu.Unlock()
				if err := waitForTokenRetry(ctx, wait, asc.ResolveRetryOptions().MaxDelay, retryErr); err != nil {
					return "", err
				}
				continue
			}
			flight = &tokenFlight{done: make(chan struct{})}
			c.tokenFlight = flight
			c.tokenMu.Unlock()
			return c.runTokenFlight(ctx, flight)
		}
		c.tokenMu.Unlock()

		select {
		case <-flight.done:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		if !flight.abandoned {
			return flight.token, flight.err
		}
	}
}

// runTokenFlight refreshes the token and publishes the outcome to the callers
// that joined flight. Failures are not cached: the next caller starts anew.
func (c *Client) runTokenFlight(ctx context.Context, flight *tokenFlight) (string, error) {
	refreshed, err := c.refreshToken(ctx)
	waitRejected := asc.IsRetryDelayExceeded(err)
	_, hasDeadline := ctx.Deadline()
	deadlineBound := hasDeadline && waitRejected && !asc.IsRetryDelayCapped(err)
	err = stripRetryableError(err)

	c.tokenMu.Lock()
	if err == nil {
		c.token = refreshed
		c.tokenRetryAt, c.tokenRetryErr = time.Time{}, nil
	}
	flight.token, flight.err = refreshed.accessToken, err
	flight.abandoned = err != nil && (deadlineBound || ctx.Err() != nil)
	c.tokenFlight = nil
	c.tokenMu.Unlock()
	close(flight.done)

	return refreshed.accessToken, err
}

// recordTokenRetryAfter holds new token refreshes until the token endpoint's
// Retry-After elapses, however the refresh that received it ends.
func (c *Client) recordTokenRetryAfter(retryAfter time.Duration, cause error) {
	if retryAfter <= 0 {
		return
	}
	retryAt := c.now().Add(retryAfter)
	c.tokenMu.Lock()
	if retryAt.After(c.tokenRetryAt) {
		c.tokenRetryAt, c.tokenRetryErr = retryAt, cause
	}
	c.tokenMu.Unlock()
}

// waitForTokenRetry waits out the token endpoint's remaining Retry-After, or
// fails fast with retryErr when it exceeds maxDelay or ctx's deadline.
func waitForTokenRetry(ctx context.Context, wait, maxDelay time.Duration, retryErr error) error {
	if wait > maxDelay {
		return &terminalTokenError{
			msg:        fmt.Sprintf("token endpoint asked to wait %s more, exceeding the %s retry cap (raise ASC_MAX_DELAY to wait longer): %v", wait, maxDelay, retryErr),
			causes:     []error{retryErr},
			retryAfter: wait,
		}
	}
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); wait >= remaining {
			return &terminalTokenError{
				msg:        fmt.Sprintf("token endpoint asked to wait %s more, which cannot be honored before the context deadline (%s remaining): %v", wait, remaining.Round(time.Millisecond), retryErr),
				causes:     []error{retryErr},
				retryAfter: wait,
			}
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) refreshToken(ctx context.Context) (tokenCache, error) {
	privateKey, err := c.privateKey()
	if err != nil {
		return tokenCache{}, err
	}

	return asc.WithRetry(ctx, func() (tokenCache, error) {
		return c.exchangeTokenOnce(ctx, privateKey)
	}, asc.ResolveRetryOptions())
}

func (c *Client) exchangeTokenOnce(ctx context.Context, privateKey *ecdsa.PrivateKey) (tokenCache, error) {
	now := c.now()
	clientSecret, err := GenerateClientSecret(c.credentials.KeyID, c.credentials.TeamID, c.credentials.ClientID, privateKey, now, clientSecretTTL)
	if err != nil {
		return tokenCache{}, err
	}

	form := url.Values{}
	form.Set("grant_type", grantClientCreds)
	form.Set("client_id", c.credentials.ClientID)
	form.Set("client_secret", clientSecret)
	form.Set("scope", tokenScope)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenCache{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		tokenErr := fmt.Errorf("token request failed: %w", err)
		if ctx.Err() == nil && asc.IsTransientTransportError(err) {
			return tokenCache{}, &asc.RetryableError{Err: tokenErr}
		}
		return tokenCache{}, tokenErr
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		readErr := fmt.Errorf("read token response: %w", err)
		if ctx.Err() == nil && asc.IsTransientTransportError(err) {
			return tokenCache{}, &asc.RetryableError{Err: readErr}
		}
		return tokenCache{}, readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var oauthErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &oauthErr) == nil {
			switch oauthErr.Error {
			case "invalid_client", "invalid_grant", "unauthorized_client":
				return tokenCache{}, fmt.Errorf("%w (%s); check ASC_ADS_CLIENT_ID, ASC_ADS_TEAM_ID, ASC_ADS_KEY_ID, and the private key, or run 'asc ads auth login' again", ErrOAuthCredentialsRejected, oauthErr.Error)
			}
		}
		apiErr := parseError(body, resp.StatusCode)
		if isRetryableAdsStatus(resp.StatusCode) {
			retryAfter := adsRetryDelay(resp.Header, now)
			c.recordTokenRetryAfter(retryAfter, apiErr)
			return tokenCache{}, &asc.RetryableError{
				Err:        apiErr,
				RetryAfter: retryAfter,
			}
		}
		return tokenCache{}, apiErr
	}

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
		Scope       string `json:"scope"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return tokenCache{}, fmt.Errorf("parse token response: %w", err)
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return tokenCache{}, fmt.Errorf("token response missing access_token")
	}
	if !strings.EqualFold(tokenResp.TokenType, "Bearer") {
		return tokenCache{}, fmt.Errorf("token response has unsupported token_type %q", tokenResp.TokenType)
	}
	expiresIn := tokenResp.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}

	return tokenCache{
		accessToken: tokenResp.AccessToken,
		// Round(0) drops the monotonic reading, which stops while the computer
		// sleeps and would keep an expired token in use after it wakes.
		expiresAt: now.Add(time.Duration(expiresIn) * time.Second).Round(0),
	}, nil
}

// AccessToken returns a bearer token for diagnostics and auth token commands.
func (c *Client) AccessToken(ctx context.Context) (string, error) {
	return c.bearerToken(ctx)
}

func (c *Client) privateKey() (*ecdsa.PrivateKey, error) {
	c.privateKeyMu.Lock()
	defer c.privateKeyMu.Unlock()

	if c.privateKeyValue != nil {
		return c.privateKeyValue, nil
	}

	var (
		key *ecdsa.PrivateKey
		err error
	)
	if strings.TrimSpace(c.credentials.PrivateKeyPEM) != "" {
		key, err = auth.LoadPrivateKeyFromPEM([]byte(c.credentials.PrivateKeyPEM))
	} else {
		key, err = auth.LoadPrivateKey(c.credentials.PrivateKeyPath)
	}
	if err != nil {
		return nil, unusableCredentialsError{err: fmt.Errorf("invalid private key: %w", err)}
	}
	c.privateKeyValue = key
	return key, nil
}

// GenerateClientSecret creates an Apple Ads OAuth client secret JWT.
func GenerateClientSecret(keyID, teamID, clientID string, privateKey *ecdsa.PrivateKey, now time.Time, lifetime time.Duration) (string, error) {
	if lifetime <= 0 {
		lifetime = clientSecretTTL
	}
	// The secret is signed with a backdated issued-at claim, so Apple's cap
	// applies to the lifetime plus that skew. Subtract instead of adding: the
	// sum overflows for a lifetime near the maximum duration and would wrap
	// past the guard.
	if lifetime > maxClientSecretSpan-jwtIssuedAtSkew {
		return "", fmt.Errorf("client secret lifetime must be <= 180 days including the %s issued-at skew", jwtIssuedAtSkew)
	}
	claims := jwt.MapClaims{
		"iss": teamID,
		"iat": jwt.NewNumericDate(now.Add(-jwtIssuedAtSkew)),
		"exp": jwt.NewNumericDate(now.Add(lifetime)),
		"aud": clientSecretAud,
		"sub": clientID,
	}
	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["kid"] = keyID

	signed, err := token.SignedString(privateKey)
	if err != nil {
		return "", fmt.Errorf("sign client secret: %w", err)
	}
	return signed, nil
}
