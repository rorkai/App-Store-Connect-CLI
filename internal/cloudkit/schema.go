package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// MaxSchemaFileBytes caps the local .ckdb files schema commands read.
const MaxSchemaFileBytes int64 = 10 << 20

// SchemaValidation is the body of POST …/schema/validate. Apple answers 200
// for invalid schemas too, with IsValid false and the parse error.
type SchemaValidation struct {
	IsValid      bool   `json:"isValid"`
	ErrorMessage string `json:"errorMessage"`
}

// ExportSchema returns the .ckdb text of the container's schema in env, which
// is DEVELOPMENT or PRODUCTION.
func (c *ManagementClient) ExportSchema(ctx context.Context, teamID, containerID, env string) ([]byte, error) {
	requestURL, err := environmentURL(teamID, containerID, env, "/schema/export")
	if err != nil {
		return nil, err
	}
	return c.do(ctx, http.MethodGet, requestURL, "text/plain, application/json", "", nil)
}

// ValidateSchema asks Apple whether schema would import into the development
// environment. It changes nothing, so read-only mode allows it.
func (c *ManagementClient) ValidateSchema(ctx context.Context, teamID, containerID string, schema []byte) (SchemaValidation, error) {
	requestURL, err := environmentURL(teamID, containerID, "DEVELOPMENT", "/schema/validate")
	if err != nil {
		return SchemaValidation{}, err
	}
	contentType, body, err := schemaForm(schema)
	if err != nil {
		return SchemaValidation{}, err
	}
	data, err := c.do(readonly.WithReadIntent(ctx), http.MethodPost, requestURL, "application/json", contentType, body)
	if err != nil {
		return SchemaValidation{}, err
	}
	var result SchemaValidation
	if err := json.Unmarshal(data, &result); err != nil {
		return SchemaValidation{}, fmt.Errorf("decode CloudKit schema validation: %w", err)
	}
	result.ErrorMessage = asc.SanitizeTerminalText(result.ErrorMessage)
	return result, nil
}

// ImportSchema replaces the development environment's schema with schema.
// Apple answers 400 with the parse error for an invalid schema.
func (c *ManagementClient) ImportSchema(ctx context.Context, teamID, containerID string, schema []byte) error {
	requestURL, err := environmentURL(teamID, containerID, "DEVELOPMENT", "/schema")
	if err != nil {
		return err
	}
	contentType, body, err := schemaForm(schema)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPut, requestURL, "application/json", contentType, body)
	return err
}

// ResetDevelopment deletes every record in the development environment and
// resets its schema to production's.
func (c *ManagementClient) ResetDevelopment(ctx context.Context, teamID, containerID string) error {
	requestURL, err := environmentURL(teamID, containerID, "DEVELOPMENT", "/reset")
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPost, requestURL, "application/json", "", nil)
	return err
}

func environmentURL(teamID, containerID, env, suffix string) (string, error) {
	team, err := PathSegment("team-id", teamID)
	if err != nil {
		return "", err
	}
	container, err := PathSegment("container", containerID)
	if err != nil {
		return "", err
	}
	return managementBaseURL + "/v1/database/teams/" + team + "/containers/" + container + "/environments/" + env + suffix, nil
}

// schemaForm returns schema as the multipart form field "file" that the
// validate and import endpoints take; a text/plain body gets 415.
func schemaForm(schema []byte) (string, []byte, error) {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	part, err := form.CreateFormFile("file", "schema.ckdb")
	if err != nil {
		return "", nil, err
	}
	if _, err := part.Write(schema); err != nil {
		return "", nil, err
	}
	if err := form.Close(); err != nil {
		return "", nil, err
	}
	return form.FormDataContentType(), buf.Bytes(), nil
}
