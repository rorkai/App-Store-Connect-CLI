package asc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ScmProviderType describes the SCM provider type metadata.
type ScmProviderType struct {
	Kind        string `json:"kind,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	IsOnPremise bool   `json:"isOnPremise,omitempty"`
}

// ScmProviderResource represents an SCM provider resource.
type ScmProviderResource struct {
	Type          ResourceType          `json:"type"`
	ID            string                `json:"id"`
	Attributes    ScmProviderAttributes `json:"attributes"`
	Links         json.RawMessage       `json:"links,omitempty"`
	Relationships json.RawMessage       `json:"relationships,omitempty"`
	api           apiAttributes
}

func (r *ScmProviderResource) UnmarshalJSON(data []byte) error {
	type alias ScmProviderResource
	var decoded struct {
		alias
		Attributes json.RawMessage `json:"attributes"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded.Attributes != nil {
		if err := unmarshalAPIAttributes(decoded.Attributes, &decoded.alias.Attributes, &decoded.api); err != nil {
			return err
		}
	}
	*r = ScmProviderResource(decoded.alias)
	return nil
}

func (r ScmProviderResource) MarshalJSON() ([]byte, error) {
	type alias ScmProviderResource
	attributes, err := r.api.marshal(r.Attributes)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		alias
		Attributes json.RawMessage `json:"attributes"`
	}{alias(r), attributes})
}

// ScmProvidersResponse is the response from SCM providers endpoints.
type ScmProvidersResponse struct {
	Data  []ScmProviderResource `json:"data"`
	Links Links                 `json:"links"`
	Meta  json.RawMessage       `json:"meta,omitempty"`
}

// GetLinks returns the links field for pagination.
func (r *ScmProvidersResponse) GetLinks() *Links {
	return &r.Links
}

// GetData returns the data field for aggregation.
func (r *ScmProvidersResponse) GetData() any {
	return r.Data
}

// ScmProviderResponse is the response from SCM provider detail endpoints.
type ScmProviderResponse struct {
	Data  ScmProviderResource `json:"data"`
	Links Links               `json:"links"`
}

// ScmRepositoryAttributes describes an SCM repository resource.
type ScmRepositoryAttributes struct {
	HTTPCloneURL     string `json:"httpCloneUrl,omitempty"`
	SSHCloneURL      string `json:"sshCloneUrl,omitempty"`
	OwnerName        string `json:"ownerName,omitempty"`
	RepositoryName   string `json:"repositoryName,omitempty"`
	LastAccessedDate string `json:"lastAccessedDate,omitempty"`
}

// ScmRepositoryRelationships describes relationships for an SCM repository.
type ScmRepositoryRelationships struct {
	GitReferences *CiRelationshipLinksOnly `json:"gitReferences,omitempty"`
	PullRequests  *CiRelationshipLinksOnly `json:"pullRequests,omitempty"`
	ScmProvider   *Relationship            `json:"scmProvider,omitempty"`
	DefaultBranch *Relationship            `json:"defaultBranch,omitempty"`
}

// ScmRepositoryResource represents an SCM repository resource.
type ScmRepositoryResource struct {
	Links         json.RawMessage             `json:"links,omitempty"`
	Type          ResourceType                `json:"type"`
	ID            string                      `json:"id"`
	Attributes    ScmRepositoryAttributes     `json:"attributes"`
	Relationships *ScmRepositoryRelationships `json:"relationships,omitempty"`
}

// ScmRepositoryResponse is the response from a single SCM repository lookup.
type ScmRepositoryResponse struct {
	Data     ScmRepositoryResource `json:"data"`
	Links    Links                 `json:"links"`
	Included json.RawMessage       `json:"included,omitempty"`
}

// ScmRepositoriesResponse is the response from SCM repositories endpoints.
type ScmRepositoriesResponse struct {
	Data     []ScmRepositoryResource `json:"data"`
	Meta     json.RawMessage         `json:"meta,omitempty"`
	Links    Links                   `json:"links"`
	Included json.RawMessage         `json:"included,omitempty"`
}

// GetLinks returns the links field for pagination.
func (r *ScmRepositoriesResponse) GetLinks() *Links {
	return &r.Links
}

// GetData returns the data field for aggregation.
func (r *ScmRepositoriesResponse) GetData() any {
	return r.Data
}

// ScmGitReferenceRelationships describes relationships for an SCM git reference.
type ScmGitReferenceRelationships struct {
	Repository *Relationship `json:"repository,omitempty"`
}

// ScmGitReferenceResource represents an SCM git reference resource.
type ScmGitReferenceResource struct {
	Type          ResourceType                  `json:"type"`
	ID            string                        `json:"id"`
	Attributes    ScmGitReferenceAttributes     `json:"attributes"`
	Relationships *ScmGitReferenceRelationships `json:"relationships,omitempty"`
	Links         json.RawMessage               `json:"links,omitempty"`
	api           apiAttributes
}

func (r *ScmGitReferenceResource) UnmarshalJSON(data []byte) error {
	type alias ScmGitReferenceResource
	var decoded struct {
		alias
		Attributes json.RawMessage `json:"attributes"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded.Attributes != nil {
		if err := unmarshalAPIAttributes(decoded.Attributes, &decoded.alias.Attributes, &decoded.api); err != nil {
			return err
		}
	}
	*r = ScmGitReferenceResource(decoded.alias)
	return nil
}

func (r ScmGitReferenceResource) MarshalJSON() ([]byte, error) {
	type alias ScmGitReferenceResource
	attributes, err := r.api.marshal(r.Attributes)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		alias
		Attributes json.RawMessage `json:"attributes"`
	}{alias(r), attributes})
}

// ScmGitReferenceResponse is the response from SCM git reference detail endpoints.
type ScmGitReferenceResponse struct {
	Data     ScmGitReferenceResource `json:"data"`
	Links    Links                   `json:"links"`
	Included json.RawMessage         `json:"included,omitempty"`
}

// ScmGitReferencesResponse is the response from SCM git references endpoints.
type ScmGitReferencesResponse struct {
	Data     []ScmGitReferenceResource `json:"data"`
	Links    Links                     `json:"links"`
	Meta     json.RawMessage           `json:"meta,omitempty"`
	Included json.RawMessage           `json:"included,omitempty"`
}

// GetLinks returns the links field for pagination.
func (r *ScmGitReferencesResponse) GetLinks() *Links {
	return &r.Links
}

// GetData returns the data field for aggregation.
func (r *ScmGitReferencesResponse) GetData() any {
	return r.Data
}

// ScmPullRequestAttributes describes an SCM pull request.
type ScmPullRequestAttributes struct {
	Title                      string `json:"title,omitempty"`
	Number                     int    `json:"number,omitempty"`
	WebURL                     string `json:"webUrl,omitempty"`
	SourceRepositoryOwner      string `json:"sourceRepositoryOwner,omitempty"`
	SourceRepositoryName       string `json:"sourceRepositoryName,omitempty"`
	SourceBranchName           string `json:"sourceBranchName,omitempty"`
	DestinationRepositoryOwner string `json:"destinationRepositoryOwner,omitempty"`
	DestinationRepositoryName  string `json:"destinationRepositoryName,omitempty"`
	DestinationBranchName      string `json:"destinationBranchName,omitempty"`
	IsClosed                   bool   `json:"isClosed,omitempty"`
	IsCrossRepository          bool   `json:"isCrossRepository,omitempty"`

	api apiAttributes
}

// ScmPullRequestRelationships describes relationships for an SCM pull request.
type ScmPullRequestRelationships struct {
	Repository *Relationship `json:"repository,omitempty"`
}

// ScmPullRequestResource represents an SCM pull request resource.
type ScmPullRequestResource struct {
	Type          ResourceType                 `json:"type"`
	ID            string                       `json:"id"`
	Attributes    ScmPullRequestAttributes     `json:"attributes"`
	Relationships *ScmPullRequestRelationships `json:"relationships,omitempty"`
	Links         json.RawMessage              `json:"links,omitempty"`
}

// ScmPullRequestsResponse is the response from SCM pull request endpoints.
type ScmPullRequestsResponse struct {
	Data     []ScmPullRequestResource `json:"data"`
	Included json.RawMessage          `json:"included,omitempty"`
	Meta     json.RawMessage          `json:"meta,omitempty"`
	Links    Links                    `json:"links"`
}

// GetLinks returns the links field for pagination.
func (r *ScmPullRequestsResponse) GetLinks() *Links {
	return &r.Links
}

// GetData returns the data field for aggregation.
func (r *ScmPullRequestsResponse) GetData() any {
	return r.Data
}

// ScmPullRequestResponse is the response from SCM pull request detail endpoints.
type ScmPullRequestResponse struct {
	Data     ScmPullRequestResource `json:"data"`
	Included json.RawMessage        `json:"included,omitempty"`
	Links    Links                  `json:"links"`
}

// GetScmRepository retrieves an SCM repository by ID.
func (c *Client) GetScmRepository(ctx context.Context, repositoryID string, opts ...ViewOption) (*ScmRepositoryResponse, error) {
	return getJSON[ScmRepositoryResponse](ctx, c, readRequest{
		Path:  fmt.Sprintf("/v1/scmRepositories/%s", strings.TrimSpace(repositoryID)),
		Query: buildViewQuery(applyOptions(opts)),
	})
}

// ResolveGitReferenceByName finds a git reference (branch or tag) by name.
// Returns an error if no reference or multiple references match the name.
func (c *Client) ResolveGitReferenceByName(ctx context.Context, repositoryID, refName string) (*ScmGitReferenceResource, error) {
	firstPage, err := c.GetScmGitReferences(ctx, repositoryID, Limit[ScmGitReferencesOption](200))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch git references: %w", err)
	}

	expectedPath := fmt.Sprintf("/v1/scmRepositories/%s/gitReferences", url.PathEscape(repositoryID))
	result, err := PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (PaginatedResponse, error) {
		canonicalURL, err := c.ValidateNoRedirectReadContinuation(ctx, nextURL, expectedPath)
		if err != nil {
			return nil, err
		}
		return c.GetScmGitReferences(ctx, repositoryID, NextURL[ScmGitReferencesOption](canonicalURL))
	})
	if err != nil {
		return nil, fmt.Errorf("failed to fetch git references: %w", err)
	}

	refsResp, ok := result.(*ScmGitReferencesResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected paginated response type %T", result)
	}
	allRefs := refsResp.Data

	if len(allRefs) == 0 {
		return nil, newXcodeCloudLookupError(ErrGitReferenceNotFound, "no git references found for repository %q", repositoryID)
	}

	// Find matching references by name
	normalizedName := strings.TrimSpace(refName)
	headsName := "refs/heads/" + normalizedName
	tagsName := "refs/tags/" + normalizedName
	var matches []ScmGitReferenceResource
	for _, ref := range allRefs {
		// Match by exact name or canonical ref (e.g., "main" or "refs/heads/main").
		canonical := ref.Attributes.CanonicalName
		if ref.Attributes.Name == normalizedName ||
			canonical == normalizedName ||
			canonical == headsName ||
			canonical == tagsName {
			if !ref.Attributes.IsDeleted {
				matches = append(matches, ref)
			}
		}
	}

	if len(matches) == 0 {
		return nil, newXcodeCloudLookupError(ErrGitReferenceNotFound, "no git reference named %q found; use --git-reference-id to specify directly", refName)
	}

	if len(matches) > 1 {
		var ids []string
		for _, ref := range matches {
			ids = append(ids, fmt.Sprintf("%s (%s)", ref.ID, ref.Attributes.CanonicalName))
		}
		return nil, newXcodeCloudLookupError(ErrGitReferenceAmbiguous, "multiple git references match %q; use --git-reference-id with one of: %s", refName, strings.Join(ids, ", "))
	}

	return &matches[0], nil
}
