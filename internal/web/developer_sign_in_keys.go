package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

const (
	signInKeyService = "APPLE_ID_AUTH_KEY_CONFIGURATION"
	pushKeyService   = "U27F4V844T"
)

var developerKeyIDPattern = &lazyregexp.Regexp{Expr: `^[A-Za-z0-9]{1,32}$`}

type DeveloperSignInKey struct {
	Raw         json.RawMessage `json:"-"`
	KeyID       string          `json:"keyId"`
	KeyName     string          `json:"keyName"`
	CanDownload bool            `json:"canDownload"`
	CanRevoke   bool            `json:"canRevoke"`
	Services    []struct {
		ID             string            `json:"id"`
		Environment    string            `json:"environment"`
		Scope          string            `json:"scope"`
		Configurations []json.RawMessage `json:"configurations"`
	} `json:"services,omitempty"`
}

type DeveloperSignInKeysResult struct {
	Keys []DeveloperSignInKey `json:"keys"`
	Raw  json.RawMessage      `json:"-"`
}

func (r *DeveloperSignInKeysResult) MarshalJSON() ([]byte, error) { return r.Raw, nil }

// developerSignInKeyDownloadRecoveryError retains a successful response that
// failed P8 validation. Apple may consume a one-time download even when it
// returns a malformed body, so callers need a private recovery path without
// exposing the response through the error text.
type developerSignInKeyDownloadRecoveryError struct {
	cause error
	body  []byte
}

func (e *developerSignInKeyDownloadRecoveryError) Error() string { return e.cause.Error() }

func (e *developerSignInKeyDownloadRecoveryError) Unwrap() error { return e.cause }

func (e *developerSignInKeyDownloadRecoveryError) RecoveryBody() []byte {
	return append([]byte(nil), e.body...)
}

// DeveloperKeyNotCreatedError reports a create request that Apple refused or
// that was never sent. A failure after the key exists is not one.
type DeveloperKeyNotCreatedError struct{ Err error }

func (e *DeveloperKeyNotCreatedError) Error() string { return "key was not created: " + e.Err.Error() }

func (e *DeveloperKeyNotCreatedError) Unwrap() error { return e.Err }

func parseDeveloperSignInKeys(body []byte) (*DeveloperSignInKeysResult, error) {
	var envelope struct {
		developerPortalLegacyResponse
		Keys []DeveloperSignInKey `json:"keys"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("invalid Developer Portal key response")}
	}
	if envelope.ResultCode == nil {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("developer portal key response missing result code")}
	}
	if *envelope.ResultCode != 0 {
		return nil, validateDeveloperPortalLegacyResponse(envelope.developerPortalLegacyResponse)
	}
	if envelope.Keys == nil {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("developer portal key response missing keys")}
	}
	for _, key := range envelope.Keys {
		if !developerKeyIDPattern.MatchString(key.KeyID) {
			return nil, &UnreadableResponseError{Err: fmt.Errorf("developer portal returned invalid key ID")}
		}
	}
	return &DeveloperSignInKeysResult{Keys: envelope.Keys, Raw: body}, nil
}

// ListDeveloperSignInKeys preserves the legacy portal envelope, including metadata
// for other authentication-key services. List is also Apple's key-family CSRF bootstrap.
func (c *Client) ListDeveloperSignInKeys(ctx context.Context) (*DeveloperSignInKeysResult, error) {
	if err := c.ensureDeveloperPortalSession(ctx); err != nil {
		return nil, err
	}
	body, err := c.doDeveloperPortalLegacyFormRequest(readonly.WithReadIntent(ctx), "/account/auth/key/list", url.Values{
		"teamId": {c.developerPortalTeamID()}, "pageNumber": {"1"}, "pageSize": {"1000"}, "sort": {"name=asc"},
	}, false)
	if err != nil {
		return nil, err
	}
	return parseDeveloperSignInKeys(body)
}

func (c *Client) GetDeveloperSignInKey(ctx context.Context, keyID string) (*DeveloperSignInKey, error) {
	if !developerKeyIDPattern.MatchString(keyID) {
		return nil, fmt.Errorf("invalid key ID")
	}
	if err := c.ensureDeveloperPortalSession(ctx); err != nil {
		return nil, err
	}
	body, err := c.doDeveloperPortalLegacyFormRequest(readonly.WithReadIntent(ctx), "/account/auth/key/get", url.Values{"teamId": {c.developerPortalTeamID()}, "keyId": {keyID}}, false)
	if err != nil {
		return nil, err
	}
	result, err := parseDeveloperSignInKeys(body)
	if err != nil {
		return nil, err
	}
	if len(result.Keys) != 1 || result.Keys[0].KeyID != keyID {
		return nil, &UnreadableResponseError{Err: fmt.Errorf("developer portal returned mismatched key")}
	}
	result.Keys[0].Raw = result.Raw
	return &result.Keys[0], nil
}

func (c *Client) CreateDeveloperSignInKey(ctx context.Context, name, bundleID string) (*DeveloperSignInKey, error) {
	if !developerKeyIDPattern.MatchString(bundleID) {
		return nil, fmt.Errorf("name and opaque bundle resource ID are required")
	}
	request := map[string]any{"isNew": true, "serviceId": signInKeyService, "identifiers": map[string]any{"bundle": []string{bundleID}}}
	detail, err := c.createDeveloperKey(ctx, name, request)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(detail.bundleIDs(signInKeyService), bundleID) {
		return nil, fmt.Errorf("key %s created, but requested Sign in with Apple bundle association was not verified; inspect before retrying", detail.KeyID)
	}
	return detail, nil
}

// pushKeyEnvironments maps APNs environments to the portal's names for them.
var pushKeyEnvironments = map[string]string{"": "all", "production": "prod", "sandbox": "sandbox"}

// CreateDeveloperPushKey creates an APNs key. With bundleIDs it is topic-specific:
// it can push to those Bundle IDs only, in one environment. Without them it is
// team-scoped, for sandbox and production, and environment must be empty.
func (c *Client) CreateDeveloperPushKey(ctx context.Context, name string, bundleIDs []string, environment string) (*DeveloperSignInKey, error) {
	portalEnvironment, ok := pushKeyEnvironments[environment]
	if !ok {
		return nil, fmt.Errorf("environment must be production or sandbox")
	}
	if (len(bundleIDs) > 0) != (environment != "") {
		return nil, fmt.Errorf("a topic-specific key requires Bundle IDs and an environment")
	}
	scope, identifiers := "team", map[string]any{}
	if len(bundleIDs) > 0 {
		bundleIDs = slices.Compact(slices.Sorted(slices.Values(bundleIDs)))
		for _, bundleID := range bundleIDs {
			if !developerKeyIDPattern.MatchString(bundleID) {
				return nil, fmt.Errorf("invalid opaque bundle resource ID")
			}
		}
		scope, identifiers["bundle"] = "topic", bundleIDs
	}
	request := map[string]any{"isNew": true, "serviceId": pushKeyService, "identifiers": identifiers, "environment": portalEnvironment, "scope": scope}
	detail, err := c.createDeveloperKey(ctx, name, request)
	if err != nil {
		return nil, err
	}
	if !detail.hasService(pushKeyService) {
		return nil, fmt.Errorf("key %s created, but the APNs service was not verified; inspect before retrying", detail.KeyID)
	}
	if len(bundleIDs) > 0 && !detail.isTopicKey(bundleIDs, portalEnvironment) {
		return nil, fmt.Errorf("key %s created, but its limit to the requested Bundle IDs and environment was not verified, so its private key was not downloaded; revoke it with asc web push-keys revoke --key-id %s --developer-team %s --confirm", detail.KeyID, detail.KeyID, c.developerPortalTeamID())
	}
	return detail, nil
}

func (c *Client) createDeveloperKey(ctx context.Context, name string, serviceRequest map[string]any) (*DeveloperSignInKey, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("key name is required")
	}
	if err := c.checkDeveloperKeyWrite(ctx, "/account/auth/key/v2/create"); err != nil {
		return nil, err
	}
	existing, err := c.ListDeveloperSignInKeys(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range existing.Keys {
		if key.KeyName == name {
			return nil, fmt.Errorf("key %s already has this name; inspect it instead of creating a duplicate", key.KeyID)
		}
	}
	payload := map[string]any{"teamId": c.developerPortalTeamID(), "name": name, "serviceConfigurationsRequests": []any{serviceRequest}}
	headers := developerPortalHeaders("")
	headers.Set("Content-Type", "application/json")
	if err := c.applyDeveloperPortalCSRF(headers, true); err != nil {
		return nil, err
	}
	body, err := c.doDeveloperPortalHTTPAndCapture(ctx, http.MethodPost, c.developerPortalOrigin()+developerPortalLegacyPath+"/account/auth/key/v2/create", payload, headers)
	var result *DeveloperSignInKeysResult
	if err == nil {
		result, err = parseDeveloperSignInKeys(body)
	}
	if err != nil && !isAmbiguousDeveloperBundleIDCapabilityWriteFailure(err) {
		return nil, &DeveloperKeyNotCreatedError{Err: err}
	}
	if err != nil {
		return nil, fmt.Errorf("key creation outcome is unknown; inspect %s before retrying: %w", c.developerKeyListCommand(), err)
	}
	if len(result.Keys) != 1 {
		return nil, fmt.Errorf("key creation returned unexpected key count; inspect %s before retrying", c.developerKeyListCommand())
	}
	keyID := result.Keys[0].KeyID
	detail, err := c.GetDeveloperSignInKey(ctx, keyID)
	if err != nil {
		return nil, fmt.Errorf("key %s created, but configuration verification failed; inspect before retrying: %w", keyID, err)
	}
	return detail, nil
}

// checkDeveloperKeyWrite refuses a key write or one-time download in read-only
// mode before its preflight reads. The download is a GET, but it uses up the
// only copy of the key.
func (c *Client) checkDeveloperKeyWrite(ctx context.Context, path string) error {
	return readonly.Check(ctx, http.MethodPost, readonly.Target(c.developerPortalOrigin()+developerPortalLegacyPath+path))
}

// developerKeyListCommand lists the keys of the team this client works on,
// which can differ from the team a later command would select.
func (c *Client) developerKeyListCommand() string {
	return "asc web sign-in-keys list --developer-team " + c.developerPortalTeamID()
}

// bundleIDs returns the resource IDs of the Bundle IDs configured for one service.
func (k *DeveloperSignInKey) bundleIDs(serviceID string) []string {
	var ids []string
	for _, service := range k.Services {
		if service.ID != serviceID {
			continue
		}
		for _, raw := range service.Configurations {
			var config struct {
				ID   string `json:"id"`
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &config) == nil && config.Type == "bundle" {
				ids = append(ids, config.ID)
			}
		}
	}
	return ids
}

// isTopicKey reports whether the APNs key is limited to exactly these Bundle IDs in this environment.
func (k *DeveloperSignInKey) isTopicKey(bundleIDs []string, environment string) bool {
	configurations := 0
	for _, service := range k.Services {
		if service.ID != pushKeyService {
			continue
		}
		if service.Scope != "topic" || service.Environment != environment {
			return false
		}
		configurations += len(service.Configurations)
	}
	got, want := k.bundleIDs(pushKeyService), slices.Clone(bundleIDs)
	if len(got) != configurations {
		return false
	}
	slices.Sort(got)
	slices.Sort(want)
	return slices.Equal(slices.Compact(got), slices.Compact(want))
}

func (k *DeveloperSignInKey) hasService(serviceID string) bool {
	for _, service := range k.Services {
		if service.ID == serviceID {
			return true
		}
	}
	return false
}

func (c *Client) DownloadDeveloperSignInKey(ctx context.Context, keyID string) ([]byte, error) {
	return c.downloadDeveloperKey(ctx, keyID, signInKeyService, "a Sign in with Apple")
}

func (c *Client) DownloadDeveloperPushKey(ctx context.Context, keyID string) ([]byte, error) {
	return c.downloadDeveloperKey(ctx, keyID, pushKeyService, "an APNs")
}

func (c *Client) downloadDeveloperKey(ctx context.Context, keyID, serviceID, label string) ([]byte, error) {
	if err := c.checkDeveloperKeyWrite(ctx, "/account/auth/key/download"); err != nil {
		return nil, err
	}
	if _, err := c.ListDeveloperSignInKeys(ctx); err != nil {
		return nil, err
	}
	key, err := c.GetDeveloperSignInKey(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if !key.hasService(serviceID) {
		return nil, fmt.Errorf("key %s is not %s key", keyID, label)
	}
	if !key.CanDownload {
		return nil, fmt.Errorf("key %s is no longer downloadable", keyID)
	}
	query := url.Values{"teamId": {c.developerPortalTeamID()}, "keyId": {keyID}}
	headers := developerPortalHeaders("")
	headers.Del("Content-Type")
	headers.Set("Accept", "application/json, text/plain, */*")
	if err := c.applyDeveloperPortalCSRF(headers, true); err != nil {
		return nil, err
	}
	body, err := c.doDeveloperPortalHTTPAndCapture(ctx, http.MethodGet, c.developerPortalOrigin()+developerPortalLegacyPath+"/account/auth/key/download?"+query.Encode(), nil, headers)
	if err != nil {
		return nil, err
	}
	if err := validateAPIKeyP8(body); err != nil {
		return nil, &developerSignInKeyDownloadRecoveryError{cause: err, body: append([]byte(nil), body...)}
	}
	return body, nil
}

func (c *Client) RevokeDeveloperSignInKey(ctx context.Context, keyID string) error {
	return c.revokeDeveloperKey(ctx, keyID, signInKeyService, "a Sign in with Apple")
}

func (c *Client) RevokeDeveloperPushKey(ctx context.Context, keyID string) error {
	return c.revokeDeveloperKey(ctx, keyID, pushKeyService, "an APNs")
}

func (c *Client) revokeDeveloperKey(ctx context.Context, keyID, serviceID, label string) error {
	if err := c.checkDeveloperKeyWrite(ctx, "/account/auth/key/revoke"); err != nil {
		return err
	}
	key, err := c.GetDeveloperSignInKey(ctx, keyID)
	if err != nil {
		return err
	}
	if !key.hasService(serviceID) {
		return fmt.Errorf("key %s is not %s key", keyID, label)
	}
	var others []string
	for _, service := range key.Services {
		if service.ID != serviceID {
			others = append(others, service.ID)
		}
	}
	if len(others) > 0 {
		return fmt.Errorf("key %s also serves %s; revoking it would stop those services too, so revoke it in the Developer Portal if that is intended", keyID, strings.Join(others, ", "))
	}
	if !key.CanRevoke {
		return fmt.Errorf("key %s cannot be revoked by this account", keyID)
	}
	if _, err := c.ListDeveloperSignInKeys(ctx); err != nil {
		return err
	}
	body, err := c.doDeveloperPortalLegacyFormRequest(ctx, "/account/auth/key/revoke", url.Values{"teamId": {c.developerPortalTeamID()}, "keyId": {keyID}}, true)
	if err != nil && !isAmbiguousDeveloperBundleIDCapabilityWriteFailure(err) {
		return fmt.Errorf("key %s was not revoked: %w", keyID, err)
	}
	if err != nil {
		return fmt.Errorf("key %s revoke outcome is unknown; inspect %s before retrying: %w", keyID, c.developerKeyListCommand(), err)
	}
	var envelope struct {
		ResultCode *int `json:"resultCode"`
	}
	if json.Unmarshal(body, &envelope) != nil || envelope.ResultCode == nil {
		return fmt.Errorf("key %s revoke returned an invalid response; inspect %s before retrying", keyID, c.developerKeyListCommand())
	}
	if *envelope.ResultCode != 0 {
		return fmt.Errorf("key %s revoke failed (result code %d)", keyID, *envelope.ResultCode)
	}
	remaining, err := c.ListDeveloperSignInKeys(ctx)
	if err != nil {
		return fmt.Errorf("key %s revoke was accepted, but verification failed; inspect %s: %w", keyID, c.developerKeyListCommand(), err)
	}
	for _, key := range remaining.Keys {
		if key.KeyID == keyID {
			return fmt.Errorf("key %s revoke was accepted, but the key is still listed; inspect %s", keyID, c.developerKeyListCommand())
		}
	}
	return nil
}
