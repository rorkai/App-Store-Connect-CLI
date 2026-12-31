package asc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// CustomerReviewResponseV1Attributes describes a customer review response.
type CustomerReviewResponseV1Attributes struct {
	ResponseBody string `json:"responseBody"`
	LastModified string `json:"lastModifiedDate,omitempty"`
	State        string `json:"state,omitempty"`
}

// CustomerReviewResponseResource is a customer review response resource.
type CustomerReviewResponseResource struct {
	Type          ResourceType                       `json:"type"`
	ID            string                             `json:"id"`
	Attributes    CustomerReviewResponseV1Attributes `json:"attributes"`
	Relationships json.RawMessage                    `json:"relationships,omitempty"`
	Links         json.RawMessage                    `json:"links,omitempty"`
}

// CustomerReviewResponseResponse is the response from customer review response detail/create/update.
type CustomerReviewResponseResponse struct {
	Data     CustomerReviewResponseResource `json:"data"`
	Included json.RawMessage                `json:"included,omitempty"`
	Links    Links                          `json:"links"`
}

// ResourceTypeCustomerReviewResponses is the resource type for customer review responses.
const ResourceTypeCustomerReviewResponses ResourceType = "customerReviewResponses"

// ResourceTypeCustomerReviews is the resource type for customer reviews.
const ResourceTypeCustomerReviews ResourceType = "customerReviews"

// CustomerReviewPublishedResponseID reads the response relationship of a listed
// review. known is false when the review does not say whether it has a response,
// as when the relationship holds only links; no response is "" and true.
func CustomerReviewPublishedResponseID(review Resource[CustomerReviewAttributes]) (id string, known bool) {
	var relationships struct {
		Response struct {
			Data json.RawMessage `json:"data"`
		} `json:"response"`
	}
	if err := json.Unmarshal(review.Relationships, &relationships); err != nil {
		return "", false
	}
	return optionalResourceID(relationships.Response.Data)
}

// ReadCustomerReviewResponseID returns the ID of the response to a review that
// exists, or "" only when App Store Connect says that it has none.
func (c *Client) ReadCustomerReviewResponseID(ctx context.Context, reviewID string) (string, error) {
	response, err := getJSON[struct {
		Data json.RawMessage `json:"data"`
	}](ctx, c, readRequest{Path: fmt.Sprintf("/v1/customerReviews/%s/response", reviewID)})
	if IsNotFoundWithParent(err, ResourceTypeCustomerReviews) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	id, known := optionalResourceID(response.Data)
	if !known {
		return "", errors.New("the answer does not say whether the review has a response")
	}
	return id, nil
}

// optionalResourceID reads a to-one "data" member, which is an explicit null
// when nothing is linked. known is false when it is absent or has no ID.
func optionalResourceID(data json.RawMessage) (id string, known bool) {
	if string(data) == "null" {
		return "", true
	}
	var resource ResourceData
	if err := json.Unmarshal(data, &resource); err != nil {
		return "", false
	}
	id = strings.TrimSpace(resource.ID)
	return id, id != ""
}
