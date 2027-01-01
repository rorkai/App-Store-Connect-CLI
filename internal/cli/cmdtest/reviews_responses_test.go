package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestReviewsUsageErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	runUsageExitCases(t, []usageExitCase{
		{
			name:    "reviews respond missing review-id",
			deps:    true,
			args:    []string{"reviews", "respond", "--response", "Thanks!"},
			wantErr: "--review-id is required",
		},
		{
			name:    "reviews respond missing response",
			deps:    true,
			args:    []string{"reviews", "respond", "--review-id", "REVIEW_123"},
			wantErr: "--response is required",
		},
		{
			name:    "reviews without subcommand missing app",
			deps:    true,
			args:    []string{"reviews"},
			wantErr: "--app is required",
		},
		{
			name:    "reviews list invalid response state",
			deps:    true,
			args:    []string{"reviews", "list", "--app", "app-1", "--response-state", "maybe"},
			wantErr: "--response-state must be one of: any, unresponded, unreplied, responded, replied",
		},
		{
			name:    "reviews list invalid response fields",
			deps:    true,
			args:    []string{"reviews", "list", "--app", "app-1", "--response-fields", "bogus"},
			wantErr: "--response-fields must be a comma-separated list of: responseBody,lastModifiedDate,state,review",
		},
		{
			name:    "reviews response view missing id",
			deps:    true,
			args:    []string{"reviews", "response", "view"},
			wantErr: "--id is required",
		},
		{
			name:    "reviews response delete missing id",
			deps:    true,
			args:    []string{"reviews", "response", "delete", "--confirm"},
			wantErr: "--id is required",
		},
		{
			name:    "reviews response delete missing confirm",
			deps:    true,
			args:    []string{"reviews", "response", "delete", "--id", "RESPONSE_123"},
			wantErr: "--confirm is required",
		},
		{
			name:    "reviews response for-review missing review-id",
			deps:    true,
			args:    []string{"reviews", "response", "for-review"},
			wantErr: "--review-id is required",
		},
	})
}

func writeReviewBatchFile(t *testing.T, body string) string {
	t.Helper()

	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "replies.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write batch file: %v", err)
	}
	return path
}

// Documented respond-batch ceilings, restated here so the CLI-level tests fail
// if the enforced limits ever drift from the published contract.
const (
	reviewBatchFileByteLimit     = 64 << 20
	reviewBatchTargetLimit       = 500
	reviewBatchResponseByteLimit = 24 << 10
)

// reviewBatchJSONOfSize returns a valid single-target batch document whose byte
// length is exactly totalSize.
func reviewBatchJSONOfSize(t *testing.T, totalSize int) string {
	t.Helper()

	envelope := func(padding int) string {
		return `{"replies":[{"response":"` + strings.Repeat("a", padding) + `","reviewIds":["review-1"]}]}`
	}
	overhead := len(envelope(0))
	if overhead > totalSize {
		t.Fatalf("cannot build a batch document as small as %d bytes", totalSize)
	}
	body := envelope(totalSize - overhead)
	if len(body) != totalSize {
		t.Fatalf("expected a %d byte batch document, got %d", totalSize, len(body))
	}
	return body
}

func reviewBatchJSONWithReviewIDs(t *testing.T, count int) string {
	t.Helper()

	reviewIDs := make([]string, 0, count)
	for i := range count {
		reviewIDs = append(reviewIDs, fmt.Sprintf(`"review-%d"`, i))
	}
	return `{"replies":[{"response":"Thanks","reviewIds":[` + strings.Join(reviewIDs, ",") + `]}]}`
}

type reviewBatchTestOutput struct {
	Summary reviewBatchTestSummary  `json:"summary"`
	Results []reviewBatchTestResult `json:"results"`
}

type reviewBatchTestSummary struct {
	Total   int `json:"total"`
	Created int `json:"created"`
	Skipped int `json:"skipped"`
	Failed  int `json:"failed"`
	Planned int `json:"planned"`
}

type reviewBatchTestResult struct {
	ReviewID           string `json:"reviewId"`
	Status             string `json:"status"`
	ResponseID         string `json:"responseId"`
	ExistingResponseID string `json:"existingResponseId"`
	Reason             string `json:"reason"`
	Error              string `json:"error"`
}

func decodeReviewBatchTestOutput(t *testing.T, stdout string) reviewBatchTestOutput {
	t.Helper()

	var payload reviewBatchTestOutput
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	return payload
}

func findReviewBatchTestResult(t *testing.T, payload reviewBatchTestOutput, reviewID string) reviewBatchTestResult {
	t.Helper()

	for _, result := range payload.Results {
		if result.ReviewID == reviewID {
			return result
		}
	}
	t.Fatalf("expected result for review %q, got %+v", reviewID, payload.Results)
	return reviewBatchTestResult{}
}

func TestReviewsRespondBatchCreatesGroupedReplies(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	inputPath := writeReviewBatchFile(t, `{
		"replies": [
			{"response": "Thanks for the feedback.", "reviewIds": ["review-1", "review-2"]}
		]
	}`)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "include=response", "limit=200"), asctest.JSON(http.StatusOK, `{
		"data": [
			{"type":"customerReviews","id":"review-1","attributes":{"rating":5}},
			{"type":"customerReviews","id":"review-2","attributes":{"rating":4}}
		],
		"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-1/customerReviews"}
	}`))
	reg.Register(asctest.POST("/v1/customerReviewResponses").JSONBody(`{"data":{"type":"customerReviewResponses","attributes":{"responseBody":"Thanks for the feedback."},"relationships":{"review":{"data":{"type":"customerReviews","id":"review-1"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"customerReviewResponses","id":"response-1","attributes":{"responseBody":"Thanks for the feedback.","state":"PENDING_PUBLISH"}}}`))
	reg.Register(asctest.POST("/v1/customerReviewResponses").JSONBody(`{"data":{"type":"customerReviewResponses","attributes":{"responseBody":"Thanks for the feedback."},"relationships":{"review":{"data":{"type":"customerReviews","id":"review-2"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"customerReviewResponses","id":"response-2","attributes":{"responseBody":"Thanks for the feedback.","state":"PENDING_PUBLISH"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--output", "json", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	postBodies := reviewResponsePostBodies(reg)
	if len(postBodies) != 2 {
		t.Fatalf("expected two create requests, got %d", len(postBodies))
	}
	var payload struct {
		AppID   string `json:"appId"`
		DryRun  bool   `json:"dryRun"`
		Summary struct {
			Total   int `json:"total"`
			Created int `json:"created"`
			Skipped int `json:"skipped"`
			Failed  int `json:"failed"`
			Planned int `json:"planned"`
		} `json:"summary"`
		Results []struct {
			ReviewID   string `json:"reviewId"`
			Status     string `json:"status"`
			ResponseID string `json:"responseId"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	if payload.AppID != "app-1" || payload.DryRun {
		t.Fatalf("unexpected payload header: %+v", payload)
	}
	if payload.Summary.Total != 2 || payload.Summary.Created != 2 || payload.Summary.Skipped != 0 || payload.Summary.Failed != 0 || payload.Summary.Planned != 0 {
		t.Fatalf("unexpected summary: %+v", payload.Summary)
	}
	if len(payload.Results) != 2 || payload.Results[0].Status != "created" || payload.Results[0].ResponseID != "response-1" {
		t.Fatalf("unexpected results: %+v", payload.Results)
	}
	if !strings.Contains(postBodies[0], `"id":"review-1"`) || !strings.Contains(postBodies[1], `"id":"review-2"`) {
		t.Fatalf("expected create requests for both reviews, got %#v", postBodies)
	}
}

func TestReviewsRespondBatchDryRunDoesNotPost(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	inputPath := writeReviewBatchFile(t, `{"replies":[{"response":"Thanks","reviewIds":["review-1","review-2"]}]}`)
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "include=response", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"customerReviews","id":"review-1"},{"type":"customerReviews","id":"review-2"}]}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--dry-run", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requests := len(reg.Requests()); requests != 1 {
		t.Fatalf("expected one preflight request, got %d", requests)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	summary := payload["summary"].(map[string]any)
	if int(summary["planned"].(float64)) != 2 || int(summary["created"].(float64)) != 0 {
		t.Fatalf("unexpected dry-run summary: %+v", summary)
	}
}

func TestReviewsRespondBatchSkipExisting(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	inputPath := writeReviewBatchFile(t, `{"replies":[{"response":"Thanks","reviewIds":["review-1","review-2"]}]}`)
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "include=response", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[
		{"type":"customerReviews","id":"review-1","relationships":{"response":{"data":{"type":"customerReviewResponses","id":"existing-response"}}}},
		{"type":"customerReviews","id":"review-2","relationships":{"response":{"data":null}}}
	]}`))
	reg.Register(asctest.POST("/v1/customerReviewResponses").JSONBody(`{"data":{"type":"customerReviewResponses","attributes":{"responseBody":"Thanks"},"relationships":{"review":{"data":{"type":"customerReviews","id":"review-2"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"customerReviewResponses","id":"response-2"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--skip-existing", "--output", "json", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if posts := len(reviewResponsePostBodies(reg)); posts != 1 {
		t.Fatalf("expected one create request, got %d", posts)
	}
	payload := decodeReviewBatchTestOutput(t, stdout)
	if payload.Summary.Skipped != 1 || payload.Summary.Created != 1 {
		t.Fatalf("unexpected skip-existing summary: %+v", payload.Summary)
	}
	skipped := findReviewBatchTestResult(t, payload, "review-1")
	if skipped.Status != "skipped" || skipped.ExistingResponseID != "existing-response" || skipped.Reason != "existing-response" {
		t.Fatalf("unexpected skipped result: %+v", skipped)
	}
}

// App Store Connect may list a review with only links to its response. That does
// not mean unanswered: a new response would replace the existing one.
func TestReviewsRespondBatchChecksReviewsListedWithoutResponseData(t *testing.T) {
	inputPath := writeReviewBatchFile(t, `{"replies":[{"response":"Thanks","reviewIds":["answered","unanswered","unclear","refused"]}]}`)
	for _, selector := range [][]string{{"--skip-existing"}, {"--response-state", "unresponded"}} {
		t.Run(selector[0], func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "include=response", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[
				{"type":"customerReviews","id":"answered","relationships":{"response":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/customerReviews/answered/response"}}}},
				{"type":"customerReviews","id":"unanswered","relationships":{"response":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/customerReviews/unanswered/response"}}}},
				{"type":"customerReviews","id":"unclear"},
				{"type":"customerReviews","id":"refused"}
			]}`))
			reg.Register(asctest.GET("/v1/customerReviews/answered/response"), asctest.JSON(http.StatusOK, `{"data":{"type":"customerReviewResponses","id":"existing-response"}}`))
			reg.Register(asctest.GET("/v1/customerReviews/unanswered/response"), asctest.JSON(http.StatusOK, `{"data":null}`))
			reg.Register(asctest.GET("/v1/customerReviews/unclear/response"), asctest.JSON(http.StatusOK, `{}`))
			reg.Register(asctest.GET("/v1/customerReviews/refused/response"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found"}]}`))
			reg.Register(asctest.POST("/v1/customerReviewResponses"), asctest.JSON(http.StatusCreated, `{"data":{"type":"customerReviewResponses","id":"new-response"}}`))

			args := append([]string{"reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--output", "json", "--confirm"}, selector...)
			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if err == nil {
				t.Fatal("want an error for the reviews whose state is unclear")
			}
			posts := reviewResponsePostBodies(reg)
			if len(posts) != 1 || !strings.Contains(posts[0], `"id":"unanswered"`) {
				t.Fatalf("responses sent = %v, want only the unanswered review", posts)
			}
			payload := decodeReviewBatchTestOutput(t, stdout)
			if got := findReviewBatchTestResult(t, payload, "answered"); got.Status != "skipped" || got.ExistingResponseID != "existing-response" {
				t.Fatalf("answered = %+v, want skipped", got)
			}
			for _, id := range []string{"unclear", "refused"} {
				if got := findReviewBatchTestResult(t, payload, id); got.Status != "failed" {
					t.Fatalf("%s = %+v, want failed", id, got)
				}
			}
		})
	}
}

func TestReviewsRespondBatchResponseStateUnrespondedSkipsRespondedReviews(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	inputPath := writeReviewBatchFile(t, `{"replies":[{"response":"Thanks","reviewIds":["review-1","review-2"]}]}`)
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "include=response", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[
		{"type":"customerReviews","id":"review-1","relationships":{"response":{"data":{"type":"customerReviewResponses","id":"existing-response"}}}},
		{"type":"customerReviews","id":"review-2","relationships":{"response":{"data":null}}}
	]}`))
	reg.Register(asctest.POST("/v1/customerReviewResponses").JSONBody(`{"data":{"type":"customerReviewResponses","attributes":{"responseBody":"Thanks"},"relationships":{"review":{"data":{"type":"customerReviews","id":"review-2"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"customerReviewResponses","id":"response-2"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--response-state", "unresponded", "--output", "json", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if posts := len(reviewResponsePostBodies(reg)); posts != 1 {
		t.Fatalf("expected one create request, got %d", posts)
	}
	payload := decodeReviewBatchTestOutput(t, stdout)
	if payload.Summary.Created != 1 || payload.Summary.Skipped != 1 {
		t.Fatalf("unexpected response-state summary: %+v", payload.Summary)
	}
	skipped := findReviewBatchTestResult(t, payload, "review-1")
	if skipped.Status != "skipped" || skipped.Reason != "response-state-mismatch" {
		t.Fatalf("unexpected response-state skipped result: %+v", skipped)
	}
}

func TestReviewsRespondBatchRejectsOversizedFileWithoutRequests(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	inputPath := writeReviewBatchFile(t, reviewBatchJSONOfSize(t, reviewBatchFileByteLimit+1))

	stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--confirm")
	if code != cmd.ExitUsage {
		t.Fatalf("expected exit code %d, got %d", cmd.ExitUsage, code)
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--file must not exceed 67108864 bytes") {
		t.Fatalf("expected batch file size rejection, got %q", stderr)
	}
}

func TestReviewsRespondBatchRejectsOversizedResponseWithoutRequests(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	oversized := `{"replies":[{"response":"` + strings.Repeat("a", reviewBatchResponseByteLimit+1) + `","reviewIds":["review-1"]}]}`
	inputPath := writeReviewBatchFile(t, oversized)

	stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--dry-run")
	if code != cmd.ExitUsage {
		t.Fatalf("expected exit code %d, got %d", cmd.ExitUsage, code)
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "replies[0].response must not exceed 24576 bytes") {
		t.Fatalf("expected response size rejection, got %q", stderr)
	}
}

func TestReviewsRespondBatchRejectsTooManyReviewIDsWithoutRequests(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	inputPath := writeReviewBatchFile(t, reviewBatchJSONWithReviewIDs(t, reviewBatchTargetLimit+1))

	stdout, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--dry-run")
	if code != cmd.ExitUsage {
		t.Fatalf("expected exit code %d, got %d", cmd.ExitUsage, code)
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--file must not contain more than 500 review ids") {
		t.Fatalf("expected batch target count rejection, got %q", stderr)
	}
}

func TestReviewsRespondBatchDryRunAtReviewIDLimit(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	inputPath := writeReviewBatchFile(t, reviewBatchJSONWithReviewIDs(t, reviewBatchTargetLimit))
	reviews := make([]string, 0, reviewBatchTargetLimit)
	for i := range reviewBatchTargetLimit {
		reviews = append(reviews, fmt.Sprintf(`{"type":"customerReviews","id":"review-%d"}`, i))
	}
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "include=response", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+strings.Join(reviews, ",")+`]}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--dry-run", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requests := len(reg.Requests()); requests != 1 {
		t.Fatalf("expected one preflight request, got %d", requests)
	}
	payload := decodeReviewBatchTestOutput(t, stdout)
	if payload.Summary.Total != reviewBatchTargetLimit || payload.Summary.Planned != reviewBatchTargetLimit {
		t.Fatalf("unexpected dry-run summary at target limit: %+v", payload.Summary)
	}
	if payload.Summary.Created != 0 || payload.Summary.Failed != 0 || payload.Summary.Skipped != 0 {
		t.Fatalf("expected only planned results at target limit: %+v", payload.Summary)
	}
}

func TestReviewsRespondBatchValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		body    string
		wantErr string
	}{
		{
			name:    "missing app",
			args:    []string{"reviews", "respond-batch", "--file", "FILE"},
			wantErr: "--app is required",
		},
		{
			name:    "missing file",
			args:    []string{"reviews", "respond-batch", "--app", "app-1"},
			wantErr: "--file is required",
		},
		{
			name:    "bad json",
			args:    []string{"reviews", "respond-batch", "--app", "app-1", "--file", "FILE", "--confirm"},
			body:    `{"replies":[`,
			wantErr: "failed to parse",
		},
		{
			name:    "trailing json",
			args:    []string{"reviews", "respond-batch", "--app", "app-1", "--file", "FILE", "--confirm"},
			body:    `{"replies":[{"response":"Thanks","reviewIds":["review-1"]}]} {"extra":true}`,
			wantErr: "multiple JSON values are not allowed",
		},
		{
			name:    "duplicate review id",
			args:    []string{"reviews", "respond-batch", "--app", "app-1", "--file", "FILE", "--confirm"},
			body:    `{"replies":[{"response":"Thanks","reviewIds":["review-1","review-1"]}]}`,
			wantErr: "duplicate review id",
		},
		{
			name:    "empty response",
			args:    []string{"reviews", "respond-batch", "--app", "app-1", "--file", "FILE", "--confirm"},
			body:    `{"replies":[{"response":" ","reviewIds":["review-1"]}]}`,
			wantErr: "response is required",
		},
		{
			name:    "invalid response state",
			args:    []string{"reviews", "respond-batch", "--app", "app-1", "--file", "FILE", "--response-state", "maybe"},
			body:    `{"replies":[{"response":"Thanks","reviewIds":["review-1"]}]}`,
			wantErr: "--response-state must be one of: any, unresponded, unreplied, responded, replied",
		},
		{
			name:    "empty review id",
			args:    []string{"reviews", "respond-batch", "--app", "app-1", "--file", "FILE", "--confirm"},
			body:    `{"replies":[{"response":"Thanks","reviewIds":[" "]}]}`,
			wantErr: "reviewIds[0] is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string(nil), test.args...)
			if strings.Contains(strings.Join(args, " "), "FILE") {
				path := writeReviewBatchFile(t, test.body)
				for i := range args {
					if args[i] == "FILE" {
						args[i] = path
					}
				}
			}

			assertUsageExitWithDeps(t, nil, args, test.wantErr)
		})
	}
}

func TestReviewsListResponseStateIncludeResponseAndResponseFields(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "exists[publishedResponse]=false", "include=response", "fields[customerReviewResponses]=responseBody,state"), asctest.JSON(http.StatusOK, `{"data":[{"type":"customerReviews","id":"review-1"}]}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "list", "--app", "app-1", "--response-state", "unreplied", "--include-response", "--response-fields", "responseBody,state", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	if len(payload.Data) != 1 || payload.Data[0].ID != "review-1" {
		t.Fatalf("unexpected review output: %+v", payload.Data)
	}
}

func TestReviewsListOnlyUnrespondedMapsToPublishedResponseFilter(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "exists[publishedResponse]=false"), asctest.JSON(http.StatusOK, `{"data":[]}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "list", "--app", "app-1", "--only-unresponded", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"data":[]`) {
		t.Fatalf("expected empty reviews output, got %q", stdout)
	}
}

func TestRunReviewsRespondBatchPartialFailureReturnsExitError(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	inputPath := writeReviewBatchFile(t, `{"replies":[{"response":"Thanks","reviewIds":["review-1","review-2"]}]}`)
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "include=response", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"customerReviews","id":"review-1"},{"type":"customerReviews","id":"review-2"}]}`))
	reg.Register(asctest.POST("/v1/customerReviewResponses").JSONBody(`{"data":{"type":"customerReviewResponses","attributes":{"responseBody":"Thanks"},"relationships":{"review":{"data":{"type":"customerReviews","id":"review-1"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"customerReviewResponses","id":"response-1"}}`))
	reg.Register(asctest.POST("/v1/customerReviewResponses").JSONBody(`{"data":{"type":"customerReviewResponses","attributes":{"responseBody":"Thanks"},"relationships":{"review":{"data":{"type":"customerReviews","id":"review-2"}}}}}`),
		asctest.JSON(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR","title":"Invalid","detail":"review response failed"}]}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "reviews", "respond-batch", "--app", "app-1", "--file", inputPath, "--output", "json", "--confirm")
	if code != cmd.ExitError {
		t.Fatalf("expected exit code %d, got %d", cmd.ExitError, code)
	}

	if want := "Error: reviews respond-batch: 1 review(s) failed\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	payload := decodeReviewBatchTestOutput(t, stdout)
	if payload.Summary.Created != 1 || payload.Summary.Failed != 1 {
		t.Fatalf("unexpected partial failure summary: %+v", payload.Summary)
	}
	failed := findReviewBatchTestResult(t, payload, "review-2")
	if failed.Status != "failed" || failed.Error == "" {
		t.Fatalf("unexpected failed result: %+v", failed)
	}
}

// App Store Connect answers a review without a response with 200 and null data,
// or with 404.
func TestReviewsResponseForReviewReturnsNotConfiguredStateWhenUnset(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	nullData := asctest.NewRegistry(t)
	nullData.Register(asctest.GET("/v1/customerReviews/review-1/response"), asctest.JSON(http.StatusOK, `{"data":null,"links":{"self":"https://api.appstoreconnect.apple.com/v1/customerReviews/review-1/response"}}`))
	notFound := asctest.NewRegistry(t)
	notFound.Register(asctest.GET("/v1/customerReviews/review-1/response"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	notFound.Register(asctest.GET("/v1/customerReviews/review-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"customerReviews","id":"review-1","attributes":{"rating":5,"title":"Great","body":"Loved it"}}}`))

	for name, reg := range map[string]*asctest.Registry{"null data": nullData, "not found": notFound} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "response", "for-review", "--review-id", "review-1", "--output", "json")
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !strings.Contains(stderr, "Warning: Customer review response is not configured for review \"review-1\".") {
				t.Fatalf("expected not-configured warning, got %q", stderr)
			}
			var payload struct {
				ReviewID   string `json:"reviewId"`
				Configured *bool  `json:"configured"`
				Message    string `json:"message"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
			}
			if payload.ReviewID != "review-1" || payload.Configured == nil || *payload.Configured || payload.Message == "" {
				t.Fatalf("stdout = %s, want review-1 with configured false and a message", stdout)
			}
		})
	}
}

// Catches JSON output dropping fields App Store Connect sent.
func TestReviewsResponseJSONKeepsEveryField(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	const body = `{"data":{"type":"customerReviewResponses","id":"response-1","attributes":{"responseBody":"Thanks","state":"PUBLISHED"},"relationships":{"review":{"data":{"type":"customerReviews","id":"review-1"}}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/customerReviewResponses/response-1"}},"included":[{"type":"customerReviews","id":"review-1"}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/customerReviewResponses/response-1"}}`

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/customerReviewResponses/response-1"), asctest.JSON(http.StatusOK, body))
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "reviews", "response", "view", "--id", "response-1", "--output", "json")
	if err != nil || strings.TrimSpace(stdout) != body {
		t.Fatalf("stdout = %s, want %s (err=%v, stderr=%s)", stdout, body, err, stderr)
	}
}

func TestReviewsResponseForReviewPreservesErrorForUnknownReviewID(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	const notFound = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"private-fixture-detail"}]}`
	for range 3 {
		reg.Register(asctest.GET("/v1/customerReviews/missing-review/response"), asctest.JSON(http.StatusNotFound, notFound))
		reg.Register(asctest.GET("/v1/customerReviews/missing-review"), asctest.JSON(http.StatusNotFound, notFound))
	}

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "reviews", "response", "for-review", "--review-id", "missing-review", "--output", "json")

	if runErr == nil {
		t.Fatal("expected error, got nil")
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(runErr.Error(), "reviews response for-review: failed to fetch:") {
		t.Fatalf("expected wrapped fetch error, got %v", runErr)
	}
	if strings.Contains(runErr.Error(), "not configured") {
		t.Fatalf("expected unknown review to remain a hard error, got %v", runErr)
	}

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "reviews", "response", "for-review", "--review-id", "missing-review")
	if code != cmd.ExitNotFound || stdout != "" ||
		!strings.Contains(stderr, "Hint: Find the customer review with asc reviews list --app APP_ID --output json. Use its data[].id as --review-id.") {
		t.Fatalf("text error: exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}

	stdout, stderr, code = runWithDeps(t, stubClient(t, reg), "--error-format", "json", "reviews", "response", "for-review", "--review-id", "missing-review", "--output", "json")
	if code != cmd.ExitNotFound || stdout != "" {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	var payload struct {
		Error struct {
			Type       string `json:"type"`
			HTTPStatus int    `json:"http_status"`
			Hint       string `json:"hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &payload); err != nil {
		t.Fatalf("decode JSON stderr %q: %v", stderr, err)
	}
	if payload.Error.Type != "resource_not_found" || payload.Error.HTTPStatus != http.StatusNotFound ||
		!strings.Contains(payload.Error.Hint, "asc reviews list --app APP_ID") ||
		!strings.Contains(payload.Error.Hint, "data[].id") || !strings.Contains(payload.Error.Hint, "--review-id") {
		t.Fatalf("unexpected JSON error %+v", payload.Error)
	}
	if strings.Contains(stderr, "missing-review") || strings.Contains(stderr, "private-fixture-detail") {
		t.Fatalf("JSON stderr leaked provider input or detail: %q", stderr)
	}
}

func reviewResponsePostBodies(reg *asctest.Registry) []string {
	var bodies []string
	for _, req := range reg.Requests() {
		if req.Method == http.MethodPost && req.URL.Path == "/v1/customerReviewResponses" {
			bodies = append(bodies, string(req.Body))
		}
	}
	return bodies
}

func TestReviewsRespondBatchAcceptsLegacyFilesWithDeprecation(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	outside := filepath.Join(root, "replies.json")
	if err := os.WriteFile(outside, []byte(`{"replies":[{"response":"Thanks","reviewIds":["review-1"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, symlink := range []bool{false, true} {
		t.Run(fmt.Sprintf("symlink=%t", symlink), func(t *testing.T) {
			path := outside
			if symlink {
				path = filepath.Join(project, "replies.json")
				if err := os.Symlink(outside, path); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/app-1/customerReviews", "include=response", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"customerReviews","id":"review-1"}]}`))
			reg.Register(asctest.POST("/v1/customerReviewResponses").JSONBody(`{"data":{"type":"customerReviewResponses","attributes":{"responseBody":"Thanks"},"relationships":{"review":{"data":{"type":"customerReviews","id":"review-1"}}}}}`), asctest.JSON(http.StatusCreated, `{"data":{"type":"customerReviewResponses","id":"response-1"}}`))
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "reviews", "respond-batch", "--app", "app-1", "--file", path, "--confirm", "--output", "json")
			if code != cmd.ExitSuccess {
				t.Fatalf("expected exit code %d, got %d (stderr %q)", cmd.ExitSuccess, code, stderr)
			}
			payload := decodeReviewBatchTestOutput(t, stdout)
			if payload.Summary.Created != 1 || len(reviewResponsePostBodies(reg)) != 1 {
				t.Fatalf("expected the legacy file response to be created, got %+v", payload)
			}
			if !strings.Contains(stderr, "Warning: --file outside the working directory or through a symlink is deprecated") || !strings.Contains(stderr, "copy the file into the project directory") {
				t.Fatalf("expected deprecation guidance, got %q", stderr)
			}
		})
	}
}
