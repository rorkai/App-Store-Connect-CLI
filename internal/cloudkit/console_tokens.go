package cloudkit

import (
	"context"
	"encoding/json"
	"fmt"
)

// APITokenType is the CKDBSecretType of a CloudKit JS API token.
const APITokenType = "API_TOKEN"

// APIToken describes a CloudKit JS API token without its value.
type APIToken struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Type           string   `json:"type"`
	Active         bool     `json:"active"`
	CreatedAt      string   `json:"createdAt,omitempty"`
	CallbackURL    string   `json:"callbackUrl,omitempty"`
	AllowedOrigins []string `json:"allowedOrigins,omitempty"`
}

func apiToken(s Secret) APIToken {
	token := APIToken{
		ID:             s.SecretID,
		Name:           sanitize(s.Name),
		Type:           s.Type,
		Active:         s.Active,
		CallbackURL:    sanitize(s.CallbackURL),
		AllowedOrigins: s.DomainRestrictions,
	}
	if s.CreatedBy != nil {
		token.CreatedAt = s.CreatedBy.Timestamp
	}
	return token
}

// APITokens returns the API tokens among secrets.
func (s Secrets) APITokens() []APIToken {
	tokens := []APIToken{}
	for _, secret := range s.OfType(APITokenType) {
		tokens = append(tokens, apiToken(secret))
	}
	return tokens
}

// APITokenRequest is the body of a CloudKit JS API token create.
type APITokenRequest struct {
	Type               string   `json:"type"`
	Name               string   `json:"name"`
	CallbackURL        string   `json:"callbackUrl,omitempty"`
	DomainRestrictions []string `json:"domainRestrictions,omitempty"`
}

// CreateAPIToken creates a CloudKit JS API token and returns it with its
// value, which Apple generates.
func (c *ConsoleClient) CreateAPIToken(ctx context.Context, secretsPath string, req APITokenRequest) (APIToken, string, error) {
	req.Type = APITokenType
	raw, err := c.Post(ctx, secretsPath, nil, req)
	if err != nil {
		return APIToken{}, "", err
	}
	var body struct {
		Secret struct {
			Secret
			Value string `json:"value"`
		} `json:"secret"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return APIToken{}, "", fmt.Errorf("decode CloudKit token: %w", err)
	}
	return apiToken(body.Secret.Secret), body.Secret.Value, nil
}
