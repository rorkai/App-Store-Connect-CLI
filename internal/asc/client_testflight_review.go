package asc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// UpdateBetaAppReviewDetail updates beta app review details by ID.
func (c *Client) UpdateBetaAppReviewDetail(ctx context.Context, detailID string, attrs BetaAppReviewDetailUpdateAttributes) (*BetaAppReviewDetailResponse, error) {
	detailID = strings.TrimSpace(detailID)
	if detailID == "" {
		return nil, fmt.Errorf("detailID is required")
	}
	if err := validateSecretMutationValue(attrs.DemoAccountPassword); err != nil {
		return nil, err
	}

	payload := BetaAppReviewDetailUpdateRequest{
		Data: BetaAppReviewDetailUpdateData{
			Type:       ResourceTypeBetaAppReviewDetails,
			ID:         detailID,
			Attributes: &attrs,
		},
	}

	body, err := BuildRequestBody(payload)
	if err != nil {
		return nil, err
	}

	data, err := c.do(ctx, "PATCH", fmt.Sprintf("/v1/betaAppReviewDetails/%s", detailID), body)
	if err != nil {
		return nil, redactSubmittedSecretFromError(err, attrs.DemoAccountPassword)
	}

	var response BetaAppReviewDetailResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	return &response, nil
}

// CreateBetaRecruitmentCriteria creates beta recruitment criteria for a group.
func (c *Client) CreateBetaRecruitmentCriteria(ctx context.Context, groupID string, filters []DeviceFamilyOsVersionFilter) (*BetaRecruitmentCriteriaResponse, error) {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return nil, fmt.Errorf("groupID is required")
	}
	if len(filters) == 0 {
		return nil, fmt.Errorf("filters are required")
	}

	payload := BetaRecruitmentCriteriaCreateRequest{
		Data: BetaRecruitmentCriteriaCreateData{
			Type: ResourceTypeBetaRecruitmentCriteria,
			Attributes: BetaRecruitmentCriteriaCreateAttributes{
				DeviceFamilyOSVersionFilters: filters,
			},
			Relationships: &BetaRecruitmentCriteriaRelationships{
				BetaGroup: &Relationship{
					Data: ResourceData{
						Type: ResourceTypeBetaGroups,
						ID:   groupID,
					},
				},
			},
		},
	}

	return sendJSON[BetaRecruitmentCriteriaResponse](ctx, c, writeRequest{
		Method:  "POST",
		Path:    "/v1/betaRecruitmentCriteria",
		Payload: payload,
	})
}

// UpdateBetaRecruitmentCriteria updates beta recruitment criteria by ID.
func (c *Client) UpdateBetaRecruitmentCriteria(ctx context.Context, criteriaID string, filters []DeviceFamilyOsVersionFilter) (*BetaRecruitmentCriteriaResponse, error) {
	criteriaID = strings.TrimSpace(criteriaID)
	if criteriaID == "" {
		return nil, fmt.Errorf("criteriaID is required")
	}
	if len(filters) == 0 {
		return nil, fmt.Errorf("filters are required")
	}

	payload := BetaRecruitmentCriteriaUpdateRequest{
		Data: BetaRecruitmentCriteriaUpdateData{
			Type: ResourceTypeBetaRecruitmentCriteria,
			ID:   criteriaID,
			Attributes: &BetaRecruitmentCriteriaUpdateAttributes{
				DeviceFamilyOSVersionFilters: filters,
			},
		},
	}

	return sendJSON[BetaRecruitmentCriteriaResponse](ctx, c, writeRequest{
		Method:  "PATCH",
		Path:    fmt.Sprintf("/v1/betaRecruitmentCriteria/%s", criteriaID),
		Payload: payload,
	})
}

// GetBetaGroupTesterUsages retrieves beta tester usage metrics for a beta group.
// An empty period omits the period query parameter.
func (c *Client) GetBetaGroupTesterUsages(ctx context.Context, groupID, period string) (*BetaGroupTesterUsagesResponse, error) {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return nil, fmt.Errorf("groupID is required")
	}

	query := url.Values{"groupBy": {"betaTesters"}}
	if period = strings.TrimSpace(period); period != "" {
		query.Set("period", period)
	}
	return getJSON[BetaGroupTesterUsagesResponse](ctx, c, readRequest{Path: fmt.Sprintf("/v1/betaGroups/%s/metrics/betaTesterUsages?%s", groupID, query.Encode())})
}
