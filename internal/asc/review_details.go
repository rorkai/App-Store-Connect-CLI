package asc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// AppStoreReviewDetailAttributes describes App Store review details.
type AppStoreReviewDetailAttributes struct {
	ContactFirstName    string `json:"contactFirstName,omitempty"`
	ContactLastName     string `json:"contactLastName,omitempty"`
	ContactPhone        string `json:"contactPhone,omitempty"`
	ContactEmail        string `json:"contactEmail,omitempty"`
	DemoAccountName     string `json:"demoAccountName,omitempty"`
	DemoAccountPassword string `json:"demoAccountPassword,omitempty"`
	DemoAccountRequired bool   `json:"demoAccountRequired,omitempty"`
	Notes               string `json:"notes,omitempty"`

	api apiAttributes
}

// GetAppStoreReviewDetailForOwnership reads only the review detail's version
// relationship so a selected app can be checked before unrestricted detail
// reads or writes.
func (c *Client) GetAppStoreReviewDetailForOwnership(ctx context.Context, detailID string) (*AppStoreReviewDetailResponse, error) {
	detailID = strings.TrimSpace(detailID)
	if detailID == "" {
		return nil, fmt.Errorf("detailID is required")
	}
	query := url.Values{}
	query.Set("fields[appStoreReviewDetails]", "appStoreVersion")
	query.Set("include", "appStoreVersion")
	return getJSON[AppStoreReviewDetailResponse](ctx, c, readRequest{
		Path:  fmt.Sprintf("/v1/appStoreReviewDetails/%s", detailID),
		Query: query.Encode(),
	})
}

// GetAppStoreReviewDetailForVersion sends GET /v1/appStoreVersions/{id}/appStoreReviewDetail.
// ASC answers HTTP 200 with {"data":null} when the version has no review
// detail, so that response returns an error wrapping ErrNotFound.
func (c *Client) GetAppStoreReviewDetailForVersion(ctx context.Context, versionID string) (*AppStoreReviewDetailResponse, error) {
	versionID = strings.TrimSpace(versionID)
	if versionID == "" {
		return nil, fmt.Errorf("versionID is required")
	}
	data, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/appStoreVersions/%s/appStoreReviewDetail", versionID), nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}
	if bytes.Equal(bytes.TrimSpace(envelope.Data), []byte("null")) {
		return nil, fmt.Errorf("review detail not found for version %q: %w", versionID, ErrNotFound)
	}
	return decodeJSON[AppStoreReviewDetailResponse](data, "")
}

// CreateAppStoreReviewDetail creates review details for a version.
func (c *Client) CreateAppStoreReviewDetail(ctx context.Context, versionID string, attrs *AppStoreReviewDetailCreateAttributes) (*AppStoreReviewDetailResponse, error) {
	versionID = strings.TrimSpace(versionID)
	if versionID == "" {
		return nil, fmt.Errorf("versionID is required")
	}
	if attrs != nil {
		if err := validateSecretMutationValue(attrs.DemoAccountPassword); err != nil {
			return nil, err
		}
	}

	payload := AppStoreReviewDetailCreateRequest{
		Data: AppStoreReviewDetailCreateData{
			Type:       ResourceTypeAppStoreReviewDetails,
			Attributes: attrs,
			Relationships: &AppStoreReviewDetailCreateRelationships{
				AppStoreVersion: &Relationship{
					Data: ResourceData{
						Type: ResourceTypeAppStoreVersions,
						ID:   versionID,
					},
				},
			},
		},
	}

	body, err := BuildRequestBody(payload)
	if err != nil {
		return nil, err
	}

	data, err := c.do(ctx, "POST", "/v1/appStoreReviewDetails", body)
	if err != nil {
		var password *string
		if attrs != nil {
			password = attrs.DemoAccountPassword
		}
		return nil, redactSubmittedSecretFromError(err, password)
	}

	var response AppStoreReviewDetailResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	return &response, nil
}

// UpdateAppStoreReviewDetail updates review details by ID.
func (c *Client) UpdateAppStoreReviewDetail(ctx context.Context, detailID string, attrs AppStoreReviewDetailUpdateAttributes) (*AppStoreReviewDetailResponse, error) {
	detailID = strings.TrimSpace(detailID)
	if detailID == "" {
		return nil, fmt.Errorf("detailID is required")
	}
	if err := validateSecretMutationValue(attrs.DemoAccountPassword); err != nil {
		return nil, err
	}

	payload := AppStoreReviewDetailUpdateRequest{
		Data: AppStoreReviewDetailUpdateData{
			Type:       ResourceTypeAppStoreReviewDetails,
			ID:         detailID,
			Attributes: &attrs,
		},
	}

	body, err := BuildRequestBody(payload)
	if err != nil {
		return nil, err
	}

	data, err := c.do(ctx, "PATCH", fmt.Sprintf("/v1/appStoreReviewDetails/%s", detailID), body)
	if err != nil {
		return nil, redactSubmittedSecretFromError(err, attrs.DemoAccountPassword)
	}

	var response AppStoreReviewDetailResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	return &response, nil
}
