package cloudkit

import (
	"context"
	"net/http"
)

// Secret is the part of Apple's CKDBSecret asc reads: a server-to-server key
// or an API token. Its value is never decoded, because Apple returns API
// token values in every list.
type Secret struct {
	SecretID string `json:"secretId"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Active   bool   `json:"active"`

	CallbackURL        string   `json:"callbackUrl,omitempty"`
	DomainRestrictions []string `json:"domainRestrictions,omitempty"`
	CreatedBy          *struct {
		Timestamp string `json:"timestamp"`
	} `json:"createdBy,omitempty"`
}

// Secrets is the body of GET .../environments/{E}/secrets.
type Secrets struct {
	Secrets []Secret `json:"secrets"`
}

// OfType returns the secrets of secretType.
func (s Secrets) OfType(secretType string) []Secret {
	out := []Secret{}
	for _, secret := range s.Secrets {
		if secret.Type == secretType {
			out = append(out, secret)
		}
	}
	return out
}

// DeleteSecret deletes the secret id: a server-to-server key or API token.
func (c *ConsoleClient) DeleteSecret(ctx context.Context, secretsPath, secretID string) error {
	id, err := PathSegment("secret-id", secretID)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodDelete, secretsPath+"/"+id, nil, nil, "application/json")
	return err
}
