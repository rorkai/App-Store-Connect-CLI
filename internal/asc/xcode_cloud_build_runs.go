package asc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// CiBuildRunExecutionProgress represents the execution progress of a build run.
type CiBuildRunExecutionProgress string

const (
	CiBuildRunExecutionProgressPending  CiBuildRunExecutionProgress = "PENDING"
	CiBuildRunExecutionProgressRunning  CiBuildRunExecutionProgress = "RUNNING"
	CiBuildRunExecutionProgressComplete CiBuildRunExecutionProgress = "COMPLETE"
)

// CiBuildRunCompletionStatus represents the completion status of a build run.
type CiBuildRunCompletionStatus string

const (
	CiBuildRunCompletionStatusSucceeded CiBuildRunCompletionStatus = "SUCCEEDED"
	CiBuildRunCompletionStatusFailed    CiBuildRunCompletionStatus = "FAILED"
	CiBuildRunCompletionStatusErrored   CiBuildRunCompletionStatus = "ERRORED"
	CiBuildRunCompletionStatusCanceled  CiBuildRunCompletionStatus = "CANCELED"
	CiBuildRunCompletionStatusSkipped   CiBuildRunCompletionStatus = "SKIPPED"
)

// CiBuildRunAttributes describes a CI build run resource.
type CiBuildRunAttributes struct {
	Number             int                         `json:"number,omitempty"`
	CreatedDate        string                      `json:"createdDate,omitempty"`
	StartedDate        string                      `json:"startedDate,omitempty"`
	FinishedDate       string                      `json:"finishedDate,omitempty"`
	SourceCommit       *CiGitRefInfo               `json:"sourceCommit,omitempty"`
	DestinationCommit  *CiGitRefInfo               `json:"destinationCommit,omitempty"`
	IsPullRequestBuild bool                        `json:"isPullRequestBuild,omitempty"`
	IssueCounts        *CiIssueCounts              `json:"issueCounts,omitempty"`
	ExecutionProgress  CiBuildRunExecutionProgress `json:"executionProgress,omitempty"`
	CompletionStatus   CiBuildRunCompletionStatus  `json:"completionStatus,omitempty"`
	StartReason        string                      `json:"startReason,omitempty"`
	CancelReason       string                      `json:"cancelReason,omitempty"`
	api                apiAttributes
}

func (a *CiBuildRunAttributes) UnmarshalJSON(data []byte) error {
	type alias CiBuildRunAttributes
	return unmarshalAPIAttributes(data, (*alias)(a), &a.api)
}

func (a CiBuildRunAttributes) MarshalJSON() ([]byte, error) {
	type alias CiBuildRunAttributes
	return a.api.marshal(alias(a))
}

// CiGitRefInfo describes git reference information.
type CiGitRefInfo struct {
	CommitSha string     `json:"commitSha,omitempty"`
	Author    *CiGitUser `json:"author,omitempty"`
	Committer *CiGitUser `json:"committer,omitempty"`
	Message   string     `json:"message,omitempty"`
	WebURL    string     `json:"webUrl,omitempty"`
}

// CiGitUser describes a git user.
type CiGitUser struct {
	DisplayName string `json:"displayName,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
}

// CiIssueCounts describes issue counts.
type CiIssueCounts struct {
	AnalyzerWarnings int `json:"analyzerWarnings,omitempty"`
	Errors           int `json:"errors,omitempty"`
	TestFailures     int `json:"testFailures,omitempty"`
	Warnings         int `json:"warnings,omitempty"`
}

// CiBuildRunBuildsRelationship distinguishes links alone from an explicit empty build list.
type CiBuildRunBuildsRelationship struct {
	Data  []ResourceData  `json:"data,omitzero"`
	Links json.RawMessage `json:"links,omitempty"`
	Meta  json.RawMessage `json:"meta,omitempty"`
}

// CiBuildRunRelationships describes relationships for a CI build run.
type CiBuildRunRelationships struct {
	Builds            *CiBuildRunBuildsRelationship `json:"builds,omitempty"`
	Workflow          *Relationship                 `json:"workflow,omitempty"`
	Product           *Relationship                 `json:"product,omitempty"`
	SourceBranchOrTag *Relationship                 `json:"sourceBranchOrTag,omitempty"`
	DestinationBranch *Relationship                 `json:"destinationBranch,omitempty"`
	Actions           *CiRelationshipLinksOnly      `json:"actions,omitempty"`
	PullRequest       *Relationship                 `json:"pullRequest,omitempty"`
}

// CiBuildRunResource represents a CI build run resource.
type CiBuildRunResource struct {
	Type          ResourceType             `json:"type"`
	ID            string                   `json:"id"`
	Attributes    CiBuildRunAttributes     `json:"attributes"`
	Relationships *CiBuildRunRelationships `json:"relationships,omitempty"`
	Links         json.RawMessage          `json:"links,omitempty"`
}

// CiBuildRunsResponse is the response from CI build runs endpoints.
type CiBuildRunsResponse struct {
	Data     []CiBuildRunResource `json:"data"`
	Links    Links                `json:"links"`
	Included json.RawMessage      `json:"included,omitempty"`
	Meta     json.RawMessage      `json:"meta,omitempty"`
}

// GetLinks returns the links field for pagination.
func (r *CiBuildRunsResponse) GetLinks() *Links {
	return &r.Links
}

// GetData returns the data field for aggregation.
func (r *CiBuildRunsResponse) GetData() any {
	return r.Data
}

// CiBuildRunResponse is the response from CI build run detail/create endpoints.
type CiBuildRunResponse struct {
	Data     CiBuildRunResource `json:"data"`
	Links    Links              `json:"links"`
	Included json.RawMessage    `json:"included,omitempty"`
}

// Query types for Xcode Cloud endpoints

type ciBuildRunGetQuery struct {
	include           []string
	fieldsCiBuildRuns []string
}

// CiBuildRunGetOption is a functional option for GetCiBuildRun.
type CiBuildRunGetOption func(*ciBuildRunGetQuery)

// WithCiBuildRunInclude includes related resources in the build run detail response.
func WithCiBuildRunInclude(relationships ...string) CiBuildRunGetOption {
	return func(q *ciBuildRunGetQuery) {
		q.include = normalizeUniqueList(append(q.include, relationships...))
	}
}

// WithCiBuildRunFields limits returned fields for ciBuildRuns resources.
func WithCiBuildRunFields(fields ...string) CiBuildRunGetOption {
	return func(q *ciBuildRunGetQuery) {
		q.fieldsCiBuildRuns = normalizeUniqueList(append(q.fieldsCiBuildRuns, fields...))
	}
}

func buildCiBuildRunGetQuery(query *ciBuildRunGetQuery) string {
	values := url.Values{}
	addCSV(values, "include", query.include)
	addCSV(values, "fields[ciBuildRuns]", query.fieldsCiBuildRuns)
	return values.Encode()
}

// CreateCiBuildRun creates a new CI build run (triggers a workflow).
func (c *Client) CreateCiBuildRun(ctx context.Context, req CiBuildRunCreateRequest) (*CiBuildRunResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	data, err := c.RawRequest(ctx, http.MethodPost, "/v1/ciBuildRuns", body)
	if err != nil {
		return nil, err
	}
	var run CiBuildRunResponse
	if err := decodeWriteResponseInto(data, "", &run); err != nil {
		return nil, err
	}
	if run.Data.Type != ResourceTypeCiBuildRuns || strings.TrimSpace(run.Data.ID) == "" {
		return nil, errors.New("expected a ciBuildRuns resource with a build run ID")
	}
	return &run, nil
}

// XcodeCloudRunResult represents the result of triggering a build run.
type XcodeCloudRunResult struct {
	BuildRunID        string `json:"buildRunId"`
	BuildNumber       int    `json:"buildNumber,omitempty"`
	WorkflowID        string `json:"workflowId"`
	WorkflowName      string `json:"workflowName,omitempty"`
	TriggerSource     string `json:"triggerSource,omitempty"`
	GitReferenceID    string `json:"gitReferenceId,omitempty"`
	GitReferenceName  string `json:"gitReferenceName,omitempty"`
	PullRequestID     string `json:"pullRequestId,omitempty"`
	SourceRunID       string `json:"sourceRunId,omitempty"`
	Clean             bool   `json:"clean,omitempty"`
	ExecutionProgress string `json:"executionProgress,omitempty"`
	CompletionStatus  string `json:"completionStatus,omitempty"`
	StartReason       string `json:"startReason,omitempty"`
	CreatedDate       string `json:"createdDate,omitempty"`
	StartedDate       string `json:"startedDate,omitempty"`
	FinishedDate      string `json:"finishedDate,omitempty"`
}

// XcodeCloudStatusResult represents the status of a build run.
type XcodeCloudStatusResult struct {
	BuildRunID        string         `json:"buildRunId"`
	BuildNumber       int            `json:"buildNumber,omitempty"`
	WorkflowID        string         `json:"workflowId,omitempty"`
	ExecutionProgress string         `json:"executionProgress"`
	CompletionStatus  string         `json:"completionStatus,omitempty"`
	StartReason       string         `json:"startReason,omitempty"`
	CancelReason      string         `json:"cancelReason,omitempty"`
	CreatedDate       string         `json:"createdDate,omitempty"`
	StartedDate       string         `json:"startedDate,omitempty"`
	FinishedDate      string         `json:"finishedDate,omitempty"`
	SourceCommit      *CiGitRefInfo  `json:"sourceCommit,omitempty"`
	IssueCounts       *CiIssueCounts `json:"issueCounts,omitempty"`
}

// IsBuildRunComplete returns true if the build run has finished.
func IsBuildRunComplete(progress CiBuildRunExecutionProgress) bool {
	return progress == CiBuildRunExecutionProgressComplete
}

// IsBuildRunSuccessful returns true if the build run completed successfully.
func IsBuildRunSuccessful(status CiBuildRunCompletionStatus) bool {
	return status == CiBuildRunCompletionStatusSucceeded
}
