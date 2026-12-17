package asc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestBetaTesterAttributesPreservesAppDevicesPresence(t *testing.T) {
	for _, tc := range []struct {
		name        string
		input       string
		wantPresent bool
		wantValue   string
	}{
		{name: "explicit empty array", input: `{"email":"tester@example.com","appDevices":[]}`, wantPresent: true, wantValue: `[]`},
		{name: "absent", input: `{"email":"tester@example.com"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attrs BetaTesterAttributes
			if err := json.Unmarshal([]byte(tc.input), &attrs); err != nil {
				t.Fatalf("unmarshal beta tester attributes: %v", err)
			}
			encoded, err := json.Marshal(attrs)
			if err != nil {
				t.Fatalf("marshal beta tester attributes: %v", err)
			}
			var output map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &output); err != nil {
				t.Fatalf("decode beta tester attributes output: %v", err)
			}
			value, present := output["appDevices"]
			if present != tc.wantPresent {
				t.Fatalf("appDevices presence = %t in %s, want %t", present, encoded, tc.wantPresent)
			}
			if tc.wantPresent && string(value) != tc.wantValue {
				t.Fatalf("appDevices JSON = %s, want %s", value, tc.wantValue)
			}
		})
	}
}

func TestGetCiProduct(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{
		"data": {
			"type": "ciProducts",
			"id": "prod-1",
			"relationships": {
				"app": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/app"}, "data": {"type": "apps", "id": "app-1"}},
				"bundleId": {"data": {"type": "bundleIds", "id": "bundle-id-1"}},
				"workflows": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/workflows"}},
				"primaryRepositories": {"data": [{"type": "scmRepositories", "id": "repo-1"}]},
				"additionalRepositories": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/additionalRepositories"}},
				"buildRuns": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/buildRuns"}}
			}
		}
	}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciProducts/prod-1" {
			t.Fatalf("expected path /v1/ciProducts/prod-1, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	got, err := client.GetCiProduct(context.Background(), "prod-1")
	if err != nil {
		t.Fatalf("GetCiProduct() error: %v", err)
	}
	relationships := got.Data.Relationships
	if relationships == nil || relationships.App == nil || relationships.App.Data == nil || relationships.App.Data.ID != "app-1" || relationships.App.Links == nil || relationships.App.Links.Related == "" {
		t.Fatalf("unexpected app relationship: %#v", relationships)
	}
	if relationships.BundleID == nil || relationships.BundleID.Data.ID != "bundle-id-1" {
		t.Fatalf("unexpected bundle ID relationship: %#v", relationships)
	}
	if relationships.Workflows == nil || relationships.Workflows.Links == nil || relationships.Workflows.Links.Related == "" {
		t.Fatalf("unexpected workflows relationship: %#v", relationships)
	}
	if relationships.PrimaryRepositories == nil || len(relationships.PrimaryRepositories.Data) != 1 {
		t.Fatalf("unexpected primary repositories relationship: %#v", relationships)
	}
	if relationships.AdditionalRepositories == nil || relationships.AdditionalRepositories.Links == nil || relationships.AdditionalRepositories.Links.Related == "" {
		t.Fatalf("unexpected additional repositories relationship: %#v", relationships)
	}
	if relationships.BuildRuns == nil || relationships.BuildRuns.Links == nil || relationships.BuildRuns.Links.Related == "" {
		t.Fatalf("unexpected build runs relationship: %#v", relationships)
	}
}

func TestGetCiWorkflow(t *testing.T) {
	const body = `{
		"links": {"self": "https://api.appstoreconnect.apple.com/v1/ciWorkflows/wf-1"},
		"data": {
			"type": "ciWorkflows",
			"id": "wf-1",
			"links": {"self": "https://api.appstoreconnect.apple.com/v1/ciWorkflows/wf-1"},
			"attributes": {
				"isLockedForEditing": false,
				"description": null,
				"branchStartCondition": {
					"source": {"isAllMatch": false},
					"filesAndFoldersRule": {
						"mode": "START_IF_ANY_FILE_MATCHES",
						"matchers": [{"directory": "Sources", "fileExtension": "swift", "fileName": "App.swift"}]
					}
				},
				"manualPullRequestStartCondition": {
					"source": {"patterns": [{"pattern": "feature/", "isPrefix": true}]},
					"destination": {"patterns": [{"pattern": "main", "isPrefix": false}]}
				},
				"actions": [{
					"name": "Archive - iOS",
					"actionType": "ARCHIVE",
					"destination": "ANY_IOS_DEVICE",
					"buildDistributionAudience": "APP_STORE_ELIGIBLE",
					"scheme": "Example",
					"platform": "IOS",
					"isRequiredToPass": true
				}]
			},
			"relationships": {
				"repository": {
					"links": {
						"self": "https://api.appstoreconnect.apple.com/v1/ciWorkflows/wf-1/relationships/repository",
						"related": "https://api.appstoreconnect.apple.com/v1/ciWorkflows/wf-1/repository"
					}
				},
				"buildRuns": {
					"links": {
						"self": "https://api.appstoreconnect.apple.com/v1/ciWorkflows/wf-1/relationships/buildRuns",
						"related": "https://api.appstoreconnect.apple.com/v1/ciWorkflows/wf-1/buildRuns"
					}
				}
			}
		}
	}`
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciWorkflows/wf-1" {
			t.Fatalf("expected path /v1/ciWorkflows/wf-1, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, jsonResponse(http.StatusOK, body))

	got, err := client.GetCiWorkflow(context.Background(), "wf-1")
	if err != nil {
		t.Fatalf("GetCiWorkflow() error: %v", err)
	}
	if len(got.Data.Attributes.Actions) != 1 || got.Data.Attributes.Actions[0].Scheme != "Example" {
		t.Fatalf("unexpected actions: %#v", got.Data.Attributes.Actions)
	}
	matchers := got.Data.Attributes.BranchStartCondition.FilesAndFoldersRule.Matchers
	if len(matchers) != 1 || matchers[0].Directory != "Sources" || matchers[0].FileExtension != "swift" || matchers[0].FileName != "App.swift" {
		t.Fatalf("unexpected file matchers: %#v", matchers)
	}
	manualPullRequest := got.Data.Attributes.ManualPullRequestStartCondition
	if manualPullRequest == nil || manualPullRequest.Destination == nil || len(manualPullRequest.Destination.Patterns) != 1 || manualPullRequest.Destination.Patterns[0].Pattern != "main" {
		t.Fatalf("unexpected manual pull request condition: %#v", manualPullRequest)
	}
	if got.Data.Relationships == nil || got.Data.Relationships.Repository == nil {
		t.Fatal("expected repository relationship")
	}
	if got.Data.Relationships.Repository.Links.Related != "https://api.appstoreconnect.apple.com/v1/ciWorkflows/wf-1/repository" {
		t.Fatalf("unexpected repository links: %#v", got.Data.Relationships.Repository.Links)
	}
	if got.Data.Relationships.BuildRuns == nil || got.Data.Relationships.BuildRuns.Links.Related == "" {
		t.Fatalf("unexpected build runs relationship: %#v", got.Data.Relationships.BuildRuns)
	}

	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}
	if !jsonEqual(encoded, []byte(body)) {
		t.Fatalf("workflow response changed: %s", encoded)
	}
}

func TestCreateCiWorkflow(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"ciWorkflows","id":"wf-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciWorkflows" {
			t.Fatalf("expected path /v1/ciWorkflows, got %s", req.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		data, ok := payload["data"].(map[string]any)
		if !ok || data["type"] != "ciWorkflows" {
			t.Fatalf("expected data.type=ciWorkflows")
		}
		attributes, ok := data["attributes"].(map[string]any)
		if !ok || attributes["name"] != "CI" || attributes["description"] != "Build and test" || attributes["containerFilePath"] != "App.xcodeproj" || attributes["isEnabled"] != true || attributes["clean"] != true {
			t.Fatalf("unexpected workflow attributes: %#v", data["attributes"])
		}
		if actions, ok := attributes["actions"].([]any); !ok || len(actions) != 0 {
			t.Fatalf("unexpected workflow actions: %#v", attributes["actions"])
		}
		relationships, ok := data["relationships"].(map[string]any)
		if !ok || len(relationships) != 4 {
			t.Fatalf("unexpected workflow relationships: %#v", data["relationships"])
		}
		assertAuthorized(t, req)
	}, response)

	body := json.RawMessage(`{
		"data": {
			"type": "ciWorkflows",
			"attributes": {
				"name": "CI",
				"description": "Build and test",
				"containerFilePath": "App.xcodeproj",
				"isEnabled": true,
				"clean": true,
				"actions": []
			},
			"relationships": {
				"product": {"data": {"type": "ciProducts", "id": "prod-1"}},
				"repository": {"data": {"type": "scmRepositories", "id": "repo-1"}},
				"xcodeVersion": {"data": {"type": "ciXcodeVersions", "id": "xcode-1"}},
				"macOsVersion": {"data": {"type": "ciMacOsVersions", "id": "macos-1"}}
			}
		}
	}`)
	if _, err := client.CreateCiWorkflow(context.Background(), body); err != nil {
		t.Fatalf("CreateCiWorkflow() error: %v", err)
	}
}

func TestUpdateCiWorkflow(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"ciWorkflows","id":"wf-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciWorkflows/wf-1" {
			t.Fatalf("expected path /v1/ciWorkflows/wf-1, got %s", req.URL.Path)
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		data, ok := payload["data"].(map[string]any)
		if !ok || data["type"] != "ciWorkflows" {
			t.Fatalf("expected data.type=ciWorkflows")
		}
		assertAuthorized(t, req)
	}, response)

	body := json.RawMessage(`{"data":{"type":"ciWorkflows","id":"wf-1"}}`)
	if _, err := client.UpdateCiWorkflow(context.Background(), "wf-1", body); err != nil {
		t.Fatalf("UpdateCiWorkflow() error: %v", err)
	}
}

func TestGetCiBuildRunsPreservesPage(t *testing.T) {
	const page = `{
		"data": [{
			"type": "ciBuildRuns", "id": "run-1",
			"attributes": {"isPullRequestBuild": false, "issueCounts": {"errors": 0}, "finishedDate": null},
			"relationships": {"builds": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciBuildRuns/run-1/builds"}}},
			"links": {"self": "https://api.appstoreconnect.apple.com/v1/ciBuildRuns/run-1"}
		}, {
			"type": "ciBuildRuns", "id": "run-2",
			"attributes": {"number": 2},
			"relationships": {"builds": {"data": []}}
		}],
		"links": {"self": "https://api.appstoreconnect.apple.com/v1/ciWorkflows/wf-1/buildRuns"},
		"meta": {"paging": {"total": 2, "limit": 50}}
	}`
	client := newTestClient(t, nil, jsonResponse(http.StatusOK, page))
	got, err := client.GetCiBuildRuns(t.Context(), "wf-1")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(got)
	if err != nil || !jsonEqual(encoded, []byte(page)) {
		t.Fatalf("build run page changed: %s, err: %v", encoded, err)
	}
}

func TestGetCiBuildRun(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{
		"data": {
			"type": "ciBuildRuns",
			"id": "run-1",
			"attributes": {"number": 1},
			"relationships": {
				"builds": {"data": [{"type": "builds", "id": "build-1"}]},
				"workflow": {"data": {"type": "ciWorkflows", "id": "wf-1"}},
				"product": {"data": {"type": "ciProducts", "id": "prod-1"}},
				"sourceBranchOrTag": {"data": {"type": "scmGitReferences", "id": "source-ref-1"}},
				"destinationBranch": {"data": {"type": "scmGitReferences", "id": "destination-ref-1"}},
				"actions": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciBuildRuns/run-1/actions"}},
				"pullRequest": {"data": {"type": "scmPullRequests", "id": "pr-1"}}
			}
		}
	}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciBuildRuns/run-1" {
			t.Fatalf("expected path /v1/ciBuildRuns/run-1, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	got, err := client.GetCiBuildRun(context.Background(), "run-1")
	if err != nil {
		t.Fatalf("GetCiBuildRun() error: %v", err)
	}
	relationships := got.Data.Relationships
	if relationships == nil || relationships.Builds == nil || len(relationships.Builds.Data) != 1 {
		t.Fatalf("unexpected builds relationship: %#v", relationships)
	}
	if relationships.Workflow == nil || relationships.Workflow.Data.ID != "wf-1" || relationships.Product == nil || relationships.Product.Data.ID != "prod-1" {
		t.Fatalf("unexpected workflow/product relationships: %#v", relationships)
	}
	if relationships.SourceBranchOrTag == nil || relationships.SourceBranchOrTag.Data.ID != "source-ref-1" || relationships.DestinationBranch == nil || relationships.DestinationBranch.Data.ID != "destination-ref-1" {
		t.Fatalf("unexpected source/destination relationships: %#v", relationships)
	}
	if relationships.Actions == nil || relationships.Actions.Links == nil || relationships.Actions.Links.Related == "" || relationships.PullRequest == nil || relationships.PullRequest.Data.ID != "pr-1" {
		t.Fatalf("unexpected actions/pull request relationships: %#v", relationships)
	}
}

func TestCreateCiBuildRun(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"ciBuildRuns","id":"run-1","attributes":{"number":1}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciBuildRuns" {
			t.Fatalf("expected path /v1/ciBuildRuns, got %s", req.URL.Path)
		}
		var payload CiBuildRunCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeCiBuildRuns {
			t.Fatalf("expected type ciBuildRuns, got %q", payload.Data.Type)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.Workflow == nil || payload.Data.Relationships.SourceBranchOrTag == nil {
			t.Fatalf("expected workflow and sourceBranchOrTag relationships")
		}
		assertAuthorized(t, req)
	}, response)

	req := CiBuildRunCreateRequest{
		Data: CiBuildRunCreateData{
			Type: ResourceTypeCiBuildRuns,
			Relationships: &CiBuildRunCreateRelationships{
				Workflow: &Relationship{
					Data: ResourceData{Type: ResourceTypeCiWorkflows, ID: "wf-1"},
				},
				SourceBranchOrTag: &Relationship{
					Data: ResourceData{Type: ResourceTypeScmGitReferences, ID: "ref-1"},
				},
			},
		},
	}
	if _, err := client.CreateCiBuildRun(context.Background(), req); err != nil {
		t.Fatalf("CreateCiBuildRun() error: %v", err)
	}
}

func TestCreateCiBuildRun_WithPullRequestAndClean(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"ciBuildRuns","id":"run-pr-1","attributes":{"number":2}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciBuildRuns" {
			t.Fatalf("expected path /v1/ciBuildRuns, got %s", req.URL.Path)
		}

		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}

		data, ok := payload["data"].(map[string]any)
		if !ok {
			t.Fatalf("expected data object in payload, got %#v", payload["data"])
		}
		attrs, ok := data["attributes"].(map[string]any)
		if !ok {
			t.Fatalf("expected attributes object in payload, got %#v", data["attributes"])
		}
		if clean, ok := attrs["clean"].(bool); !ok || !clean {
			t.Fatalf("expected attributes.clean=true, got %#v", attrs["clean"])
		}

		relationships, ok := data["relationships"].(map[string]any)
		if !ok {
			t.Fatalf("expected relationships object in payload, got %#v", data["relationships"])
		}
		if _, ok := relationships["workflow"]; !ok {
			t.Fatalf("expected workflow relationship, got %#v", relationships)
		}
		if _, ok := relationships["pullRequest"]; !ok {
			t.Fatalf("expected pullRequest relationship, got %#v", relationships)
		}
		if _, ok := relationships["sourceBranchOrTag"]; ok {
			t.Fatalf("did not expect sourceBranchOrTag relationship, got %#v", relationships)
		}
		if _, ok := relationships["buildRun"]; ok {
			t.Fatalf("did not expect buildRun relationship, got %#v", relationships)
		}

		assertAuthorized(t, req)
	}, response)

	clean := true
	req := CiBuildRunCreateRequest{
		Data: CiBuildRunCreateData{
			Type:       ResourceTypeCiBuildRuns,
			Attributes: &CiBuildRunCreateAttributes{Clean: &clean},
			Relationships: &CiBuildRunCreateRelationships{
				Workflow: &Relationship{
					Data: ResourceData{Type: ResourceTypeCiWorkflows, ID: "wf-1"},
				},
				PullRequest: &Relationship{
					Data: ResourceData{Type: ResourceTypeScmPullRequests, ID: "pr-1"},
				},
			},
		},
	}

	if _, err := client.CreateCiBuildRun(context.Background(), req); err != nil {
		t.Fatalf("CreateCiBuildRun() error: %v", err)
	}
}

func TestCreateCiBuildRun_WithSourceBuildRunOnly(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"ciBuildRuns","id":"run-rerun-1","attributes":{"number":3}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciBuildRuns" {
			t.Fatalf("expected path /v1/ciBuildRuns, got %s", req.URL.Path)
		}

		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}

		data, ok := payload["data"].(map[string]any)
		if !ok {
			t.Fatalf("expected data object in payload, got %#v", payload["data"])
		}
		if _, ok := data["attributes"]; ok {
			t.Fatalf("did not expect attributes in payload, got %#v", data["attributes"])
		}

		relationships, ok := data["relationships"].(map[string]any)
		if !ok {
			t.Fatalf("expected relationships object in payload, got %#v", data["relationships"])
		}
		if _, ok := relationships["buildRun"]; !ok {
			t.Fatalf("expected buildRun relationship, got %#v", relationships)
		}
		if _, ok := relationships["workflow"]; ok {
			t.Fatalf("did not expect workflow relationship, got %#v", relationships)
		}
		if _, ok := relationships["sourceBranchOrTag"]; ok {
			t.Fatalf("did not expect sourceBranchOrTag relationship, got %#v", relationships)
		}
		if _, ok := relationships["pullRequest"]; ok {
			t.Fatalf("did not expect pullRequest relationship, got %#v", relationships)
		}

		assertAuthorized(t, req)
	}, response)

	req := CiBuildRunCreateRequest{
		Data: CiBuildRunCreateData{
			Type: ResourceTypeCiBuildRuns,
			Relationships: &CiBuildRunCreateRelationships{
				BuildRun: &Relationship{
					Data: ResourceData{Type: ResourceTypeCiBuildRuns, ID: "run-1"},
				},
			},
		},
	}

	if _, err := client.CreateCiBuildRun(context.Background(), req); err != nil {
		t.Fatalf("CreateCiBuildRun() error: %v", err)
	}
}

func TestGetCiBuildAction(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{
		"data": {
			"type": "ciBuildActions",
			"id": "action-1",
			"attributes": {"name": "Archive", "isRequiredToPass": false},
			"relationships": {
				"buildRun": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciBuildActions/action-1/buildRun"}, "data": {"type": "ciBuildRuns", "id": "run-1"}},
				"artifacts": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciBuildActions/action-1/artifacts"}},
				"issues": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciBuildActions/action-1/issues"}},
				"testResults": {"links": {"related": "https://api.appstoreconnect.apple.com/v1/ciBuildActions/action-1/testResults"}}
			}
		}
	}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciBuildActions/action-1" {
			t.Fatalf("expected path /v1/ciBuildActions/action-1, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	got, err := client.GetCiBuildAction(context.Background(), "action-1")
	if err != nil {
		t.Fatalf("GetCiBuildAction() error: %v", err)
	}
	if got.Data.Attributes.IsRequiredToPass == nil || *got.Data.Attributes.IsRequiredToPass {
		t.Fatalf("expected explicit false isRequiredToPass, got %#v", got.Data.Attributes.IsRequiredToPass)
	}
	relationships := got.Data.Relationships
	if relationships == nil || relationships.BuildRun == nil || relationships.BuildRun.Data == nil || relationships.BuildRun.Data.ID != "run-1" || relationships.BuildRun.Links == nil || relationships.BuildRun.Links.Related == "" {
		t.Fatalf("unexpected build run relationship: %#v", relationships)
	}
	if relationships.Artifacts == nil || relationships.Artifacts.Links == nil || relationships.Artifacts.Links.Related == "" || relationships.Issues == nil || relationships.Issues.Links == nil || relationships.Issues.Links.Related == "" || relationships.TestResults == nil || relationships.TestResults.Links == nil || relationships.TestResults.Links.Related == "" {
		t.Fatalf("unexpected action resource relationships: %#v", relationships)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}
	if !strings.Contains(string(encoded), `"isRequiredToPass":false`) {
		t.Fatalf("action response lost explicit false isRequiredToPass: %s", encoded)
	}
}

func TestDownloadCiArtifact_NoAuthHeader(t *testing.T) {
	downloadURL := "https://appstoreconnect.apple.com/artifacts/artifact.zip"
	response := rawResponse("artifact-data")
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.String() != downloadURL {
			t.Fatalf("expected URL %q, got %q", downloadURL, req.URL.String())
		}
		if req.Header.Get("Authorization") != "" {
			t.Fatalf("expected no Authorization header")
		}
	}, response)

	download, err := client.DownloadCiArtifact(context.Background(), downloadURL)
	if err != nil {
		t.Fatalf("DownloadCiArtifact() error: %v", err)
	}
	_ = download.Body.Close()
}

func TestDownloadCiArtifact_ICloudContentHostAllowed(t *testing.T) {
	downloadURL := "https://cvws.icloud-content.com/artifact.zip"
	response := rawResponse("artifact-data")
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.String() != downloadURL {
			t.Fatalf("expected URL %q, got %q", downloadURL, req.URL.String())
		}
		if req.Header.Get("Authorization") != "" {
			t.Fatalf("expected no Authorization header")
		}
	}, response)

	download, err := client.DownloadCiArtifact(context.Background(), downloadURL)
	if err != nil {
		t.Fatalf("DownloadCiArtifact() error: %v", err)
	}
	_ = download.Body.Close()
}

func TestDownloadCiArtifact_UntrustedHost(t *testing.T) {
	downloadURL := "https://downloads.example.com/artifact.zip"
	client := newTestClient(t, nil, nil)

	if _, err := client.DownloadCiArtifact(context.Background(), downloadURL); err == nil {
		t.Fatal("expected error for untrusted host")
	}
}

func TestDownloadCiArtifact_InvalidScheme(t *testing.T) {
	client := newTestClient(t, nil, nil)
	if _, err := client.DownloadCiArtifact(context.Background(), "http://downloads.example.com/artifact.zip"); err == nil {
		t.Fatal("expected error for insecure scheme")
	}
}

func TestDownloadCiArtifact_EmptyHost(t *testing.T) {
	client := newTestClient(t, nil, nil)
	if _, err := client.DownloadCiArtifact(context.Background(), "https:///artifact.zip"); err == nil {
		t.Fatal("expected error for empty host")
	}
}

func TestDownloadCiArtifact_CDNHostRequiresSignature(t *testing.T) {
	downloadURL := "https://example.cloudfront.net/artifact.zip"
	client := newTestClient(t, nil, nil)

	if _, err := client.DownloadCiArtifact(context.Background(), downloadURL); err == nil {
		t.Fatal("expected error for unsigned CDN host")
	}
}

func TestDownloadCiArtifact_CDNHostWithSignature(t *testing.T) {
	downloadURL := "https://example.cloudfront.net/artifact.zip?Signature=abc&Key-Pair-Id=key"
	response := rawResponse("artifact-data")
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.String() != downloadURL {
			t.Fatalf("expected URL %q, got %q", downloadURL, req.URL.String())
		}
		if req.Header.Get("Authorization") != "" {
			t.Fatalf("expected no Authorization header")
		}
	}, response)

	download, err := client.DownloadCiArtifact(context.Background(), downloadURL)
	if err != nil {
		t.Fatalf("DownloadCiArtifact() error: %v", err)
	}
	_ = download.Body.Close()
}

func TestResolveCiWorkflowByName_CaseInsensitive(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"ciWorkflows","id":"wf-1","attributes":{"name":"CI Build"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.Path != "/v1/ciProducts/prod-1/workflows" {
			t.Fatalf("expected path /v1/ciProducts/prod-1/workflows, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	workflow, err := client.ResolveCiWorkflowByName(context.Background(), "prod-1", "ci build")
	if err != nil {
		t.Fatalf("ResolveCiWorkflowByName() error: %v", err)
	}
	if workflow.ID != "wf-1" {
		t.Fatalf("expected workflow ID wf-1, got %q", workflow.ID)
	}
}

func TestResolveCiWorkflowByName_NoMatch(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"ciWorkflows","id":"wf-1","attributes":{"name":"Deploy"}}]}`)
	client := newTestClient(t, nil, response)

	if _, err := client.ResolveCiWorkflowByName(context.Background(), "prod-1", "ci"); err == nil {
		t.Fatal("expected error")
	}
}

func TestResolveCiWorkflowByName_FollowsPagination(t *testing.T) {
	next := "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/workflows?cursor=abc"
	client := newTestClient(
		t, func(req *http.Request) {
			assertAuthorized(t, req)
		},
		jsonResponse(http.StatusOK, `{"data":[{"type":"ciWorkflows","id":"wf-1","attributes":{"name":"Deploy"}}],"links":{"next":"`+next+`"}}`),
		jsonResponse(http.StatusOK, `{"data":[{"type":"ciWorkflows","id":"wf-2","attributes":{"name":"CI Build"}}]}`),
	)

	workflow, err := client.ResolveCiWorkflowByName(context.Background(), "prod-1", "ci build")
	if err != nil {
		t.Fatalf("ResolveCiWorkflowByName() error: %v", err)
	}
	if workflow.ID != "wf-2" {
		t.Fatalf("expected workflow ID wf-2, got %q", workflow.ID)
	}
}

func TestResolveCiWorkflowByName_RejectsRepeatedNextURL(t *testing.T) {
	next := "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/workflows?cursor=repeat"
	requests := 0
	client := newTestClient(
		t, func(req *http.Request) {
			requests++
			assertAuthorized(t, req)
		},
		jsonResponse(http.StatusOK, `{"data":[{"type":"ciWorkflows","id":"wf-1","attributes":{"name":"Deploy"}}],"links":{"next":"`+next+`"}}`),
		jsonResponse(http.StatusOK, `{"data":[{"type":"ciWorkflows","id":"wf-2","attributes":{"name":"Release"}}],"links":{"next":"`+next+`"}}`),
	)

	_, err := client.ResolveCiWorkflowByName(context.Background(), "prod-1", "ci build")
	if !errors.Is(err, ErrRepeatedPaginationURL) {
		t.Fatalf("expected ErrRepeatedPaginationURL, got %v", err)
	}
	if requests != 2 {
		t.Fatalf("expected repeated next URL to stop after two requests, got %d", requests)
	}
}

func TestResolveGitReferenceByName_CanonicalMatch(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"scmGitReferences","id":"ref-1","attributes":{"name":"main","canonicalName":"refs/heads/main","isDeleted":false}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.Path != "/v1/scmRepositories/repo-1/gitReferences" {
			t.Fatalf("expected path /v1/scmRepositories/repo-1/gitReferences, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	ref, err := client.ResolveGitReferenceByName(context.Background(), "repo-1", "main")
	if err != nil {
		t.Fatalf("ResolveGitReferenceByName() error: %v", err)
	}
	if ref.ID != "ref-1" {
		t.Fatalf("expected git reference ID ref-1, got %q", ref.ID)
	}
}

func TestResolveGitReferenceByName_SuffixMatchNotAllowed(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"scmGitReferences","id":"ref-1","attributes":{"name":"feature/main","canonicalName":"refs/heads/feature/main","isDeleted":false}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.Path != "/v1/scmRepositories/repo-1/gitReferences" {
			t.Fatalf("expected path /v1/scmRepositories/repo-1/gitReferences, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.ResolveGitReferenceByName(context.Background(), "repo-1", "main"); err == nil {
		t.Fatal("expected error")
	}
}

func TestResolveGitReferenceByName_NoMatch(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"scmGitReferences","id":"ref-1","attributes":{"name":"develop","canonicalName":"refs/heads/develop","isDeleted":false}}]}`)
	client := newTestClient(t, nil, response)

	if _, err := client.ResolveGitReferenceByName(context.Background(), "repo-1", "main"); err == nil {
		t.Fatal("expected error")
	}
}

func TestGetBundleIDs_SplitsLongIdentifierFilter(t *testing.T) {
	identifiers := make([]string, 0, 1500)
	for range 1500 {
		identifiers = append(identifiers, "a")
	}
	rawIdentifierFilter := strings.Join(identifiers, ",")
	if len(rawIdentifierFilter) > bundleIDsIdentifierFilterMaxLength {
		t.Fatalf("test setup expected raw filter length <= %d, got %d", bundleIDsIdentifierFilterMaxLength, len(rawIdentifierFilter))
	}

	requests := 0
	client := newTestServerClient(t, func(w http.ResponseWriter, req *http.Request) {
		requests++
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/bundleIds" {
			t.Fatalf("expected path /v1/bundleIds, got %s", req.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		if requests == 1 && req.URL.Query().Get("include") != "profiles" {
			t.Fatalf("expected include=profiles on the first split request, got %q", req.URL.Query().Get("include"))
		}
		if requests == 2 {
			if req.URL.Query().Get("cursor") != "chunk-one-next" {
				t.Fatalf("expected next page cursor, got query %q", req.URL.RawQuery)
			}
			assertAuthorized(t, req)
			_, _ = io.WriteString(w, `{"data":[{"type":"bundleIds","id":"bid-2","attributes":{"identifier":"com.example.one.more"}}],"included":[{"type":"profiles","id":"profile-1","attributes":{"name":"First"}},{"type":"profiles","id":"profile-2","attributes":{"name":"Second"}}]}`)
			return
		}
		filter := req.URL.Query().Get("filter[identifier]")
		if filter == "" {
			t.Fatal("expected filter[identifier]")
		}
		if len(req.URL.RequestURI()) > bundleIDsIdentifierFilterMaxLength {
			t.Fatalf("expected encoded request URI to be chunked below %d chars, got %d", bundleIDsIdentifierFilterMaxLength, len(req.URL.RequestURI()))
		}
		assertAuthorized(t, req)
		if requests == 3 {
			_, _ = io.WriteString(w, `{"data":[{"type":"bundleIds","id":"bid-3","attributes":{"identifier":"com.example.two"}}],"included":[{"type":"profiles","id":"profile-2","attributes":{"name":"Second"}},{"type":"apps","id":"app-1","attributes":{"name":"Example"}}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"type":"bundleIds","id":"bid-1","attributes":{"identifier":"com.example.one"}}],"included":[{"type":"profiles","id":"profile-1","attributes":{"name":"First"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/bundleIds?cursor=chunk-one-next"}}`)
	})

	resp, err := client.GetBundleIDs(context.Background(), WithBundleIDsFilterIdentifier(rawIdentifierFilter), WithBundleIDsInclude([]string{"profiles"}))
	if err != nil {
		t.Fatalf("GetBundleIDs() error: %v", err)
	}
	if requests != 3 {
		t.Fatalf("expected split requests to paginate each chunk, got %d", requests)
	}
	if len(resp.Data) != 3 {
		t.Fatalf("expected aggregated bundle IDs from split requests, got %d", len(resp.Data))
	}
	var included []Resource[json.RawMessage]
	if err := json.Unmarshal(resp.Included, &included); err != nil {
		t.Fatalf("decode aggregated included resources: %v", err)
	}
	if len(included) != 3 {
		t.Fatalf("expected three unique included resources, got %d", len(included))
	}
	wantIncluded := []struct {
		typeName string
		id       string
	}{
		{typeName: "profiles", id: "profile-1"},
		{typeName: "profiles", id: "profile-2"},
		{typeName: "apps", id: "app-1"},
	}
	for i, want := range wantIncluded {
		if included[i].Type != ResourceType(want.typeName) || included[i].ID != want.id {
			t.Fatalf("included[%d] = %s/%s, want %s/%s", i, included[i].Type, included[i].ID, want.typeName, want.id)
		}
	}
}

func TestGetBundleIDs_SplitIdentifierFilterPreservesEmptyDataArray(t *testing.T) {
	identifiers := make([]string, 0, 1500)
	for range 1500 {
		identifiers = append(identifiers, "a")
	}

	client := newTestServerClient(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[]}`)
	})

	resp, err := client.GetBundleIDs(context.Background(), WithBundleIDsFilterIdentifier(strings.Join(identifiers, ",")))
	if err != nil {
		t.Fatalf("GetBundleIDs() error: %v", err)
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if !strings.Contains(string(encoded), `"data":[]`) {
		t.Fatalf("encoded response = %s, want an empty data array", encoded)
	}
}

func TestGetBundleIDs_RejectsExplicitSplitPaginationDisabled(t *testing.T) {
	identifiers := make([]string, 0, 1500)
	for range 1500 {
		identifiers = append(identifiers, "a")
	}
	requests := 0
	client := newTestClient(t, func(req *http.Request) {
		requests++
		t.Fatalf("split pagination rejection should happen before HTTP: %s", req.URL.String())
	}, jsonResponse(http.StatusOK, `{"data":[]}`))

	_, err := client.GetBundleIDs(
		context.Background(),
		WithBundleIDsFilterIdentifier(strings.Join(identifiers, ",")),
		WithBundleIDsSplitPagination(false),
	)
	if err == nil || !strings.Contains(err.Error(), "requires --paginate") {
		t.Fatalf("GetBundleIDs() error = %v, want pagination requirement", err)
	}
	if requests != 0 {
		t.Fatalf("request count = %d, want no HTTP request", requests)
	}
}

func TestGetBundleIDs_SplitIdentifierFilterAccountsForModerateQueryOverhead(t *testing.T) {
	identifiers := make([]string, 0, 400)
	for i := 0; i < 400; i++ {
		identifiers = append(identifiers, fmt.Sprintf("com.example.%012d", i))
	}
	rawIdentifierFilter := strings.Join(identifiers, ",")
	names := []string{"Example One", "Example Two", "Example Three", "Example Four", "Example Five"}
	fields := []string{"name", "identifier", "platform"}
	profileFields := []string{"name", "expirationDate"}
	capabilityFields := []string{"capabilityType", "settings"}
	appFields := []string{"name", "bundleId"}
	include := []string{"profiles", "bundleIdCapabilities", "app"}

	baseChunks, err := splitBundleIDsIdentifierFilter(&bundleIDsQuery{identifier: rawIdentifierFilter})
	if err != nil {
		t.Fatalf("split baseline identifier filter: %v", err)
	}
	query := &bundleIDsQuery{
		identifier:                 rawIdentifierFilter,
		names:                      names,
		fields:                     fields,
		profilesFields:             profileFields,
		bundleIDCapabilitiesFields: capabilityFields,
		appFields:                  appFields,
		include:                    include,
		profilesLimit:              50,
		bundleIDCapabilitiesLimit:  50,
	}
	overheadChunks, err := splitBundleIDsIdentifierFilter(query)
	if err != nil {
		t.Fatalf("split identifier filter with query overhead: %v", err)
	}
	if len(overheadChunks) <= len(baseChunks) {
		t.Fatalf("moderate query overhead produced %d chunks, baseline produced %d; want smaller chunks", len(overheadChunks), len(baseChunks))
	}

	idByIdentifier := make(map[string]string, len(identifiers))
	for index, identifier := range identifiers {
		idByIdentifier[identifier] = fmt.Sprintf("bundle-%03d", index)
	}
	covered := make(map[string]struct{}, len(identifiers))
	requests := 0
	client := newTestServerClient(t, func(w http.ResponseWriter, req *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		if len(req.URL.RequestURI()) > bundleIDsIdentifierFilterMaxLength {
			t.Fatalf("request %d URI length = %d, want <= %d: %s", requests, len(req.URL.RequestURI()), bundleIDsIdentifierFilterMaxLength, req.URL.RequestURI())
		}
		values := req.URL.Query()
		if values.Get("filter[name]") != strings.Join(names, ",") || values.Get("fields[bundleIds]") != strings.Join(fields, ",") || values.Get("fields[profiles]") != strings.Join(profileFields, ",") || values.Get("fields[bundleIdCapabilities]") != strings.Join(capabilityFields, ",") || values.Get("fields[apps]") != strings.Join(appFields, ",") || values.Get("include") != strings.Join(include, ",") {
			t.Fatalf("request %d lost query overhead: %s", requests, req.URL.RequestURI())
		}
		for _, identifier := range strings.Split(values.Get("filter[identifier]"), ",") {
			if identifier == "" {
				t.Fatal("split request missing identifier")
			}
			if _, ok := idByIdentifier[identifier]; !ok {
				t.Fatalf("split request contained unexpected identifier %q", identifier)
			}
			if _, ok := covered[identifier]; ok {
				t.Fatalf("identifier %q appeared in multiple chunks", identifier)
			}
			covered[identifier] = struct{}{}
		}
		resources := make([]string, 0)
		for _, identifier := range strings.Split(values.Get("filter[identifier]"), ",") {
			resources = append(resources, fmt.Sprintf(`{"type":"bundleIds","id":"%s","attributes":{"identifier":"%s"}}`, idByIdentifier[identifier], identifier))
		}
		_, _ = io.WriteString(w, `{"data":[`+strings.Join(resources, ",")+`]}`)
	})

	resp, err := client.GetBundleIDs(
		context.Background(),
		WithBundleIDsFilterIdentifier(rawIdentifierFilter),
		WithBundleIDsFilterNames(names),
		WithBundleIDsFields(fields),
		WithBundleIDsProfilesFields(profileFields),
		WithBundleIDsCapabilitiesFields(capabilityFields),
		WithBundleIDsAppFields(appFields),
		WithBundleIDsInclude(include),
		WithBundleIDsProfilesLimit(50),
		WithBundleIDsCapabilitiesLimit(50),
	)
	if err != nil {
		t.Fatalf("GetBundleIDs() error: %v", err)
	}
	if requests != len(overheadChunks) || len(resp.Data) != len(identifiers) || len(covered) != len(identifiers) {
		t.Fatalf("split coverage = requests %d/%d, data %d/%d, identifiers %d/%d; want every identifier covered once", requests, len(overheadChunks), len(resp.Data), len(identifiers), len(covered), len(identifiers))
	}
}

func TestGetBundleIDs_SplitIdentifierFilterRejectsRepeatedNextURL(t *testing.T) {
	identifiers := make([]string, 0, 1500)
	for range 1500 {
		identifiers = append(identifiers, "a")
	}
	nextURL := "https://api.appstoreconnect.apple.com/v1/bundleIds?cursor=repeat"

	requests := 0
	client := newTestServerClient(t, func(w http.ResponseWriter, req *http.Request) {
		requests++
		assertAuthorized(t, req)
		w.Header().Set("Content-Type", "application/json")
		if requests == 1 {
			_, _ = io.WriteString(w, `{"data":[{"type":"bundleIds","id":"bid-1","attributes":{"identifier":"com.example.one"}}],"links":{"next":"`+nextURL+`"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"type":"bundleIds","id":"bid-2","attributes":{"identifier":"com.example.two"}}],"links":{"next":"`+nextURL+`"}}`)
	})

	_, err := client.GetBundleIDs(context.Background(), WithBundleIDsFilterIdentifier(strings.Join(identifiers, ",")))
	if !errors.Is(err, ErrRepeatedPaginationURL) {
		t.Fatalf("expected ErrRepeatedPaginationURL, got %v", err)
	}
	if requests != 2 {
		t.Fatalf("expected repeated next URL to stop after two requests, got %d", requests)
	}
}

func TestPaginateBundleIDsRejectsRepeatedNextURL(t *testing.T) {
	// The second page repeats the first page's next link as a relative URL.
	firstPage := &BundleIDsResponse{Links: Links{Next: "https://api.appstoreconnect.apple.com/v1/bundleIds?cursor=AQ"}}
	fetches := 0
	_, err := PaginateBundleIDs(context.Background(), firstPage, func(context.Context, string) (*BundleIDsResponse, error) {
		fetches++
		if fetches > 5 {
			return nil, fmt.Errorf("pagination did not stop after %d fetches", fetches-1)
		}
		return &BundleIDsResponse{Links: Links{Next: "/v1/bundleIds?cursor=AQ"}}, nil
	})
	if !errors.Is(err, ErrRepeatedPaginationURL) {
		t.Fatalf("expected ErrRepeatedPaginationURL, got %v", err)
	}
	if fetches != 1 {
		t.Fatalf("expected the repeated link to stop after one fetch, got %d", fetches)
	}
}

func TestGetBundleIDs_SortsAfterSplitIdentifierFilter(t *testing.T) {
	identifiers := make([]string, 0, 250)
	for i := 0; i < 250; i++ {
		identifiers = append(identifiers, fmt.Sprintf("com.example.%012d", i))
	}
	rawIdentifierFilter := strings.Join(identifiers, ",")

	const firstPage = `{"data":[
		{"type":"bundleIds","id":"bundle-z","attributes":{"name":"Zulu","identifier":"com.example.z","platform":"MAC_OS","seedId":"seed-z"}},
		{"type":"bundleIds","id":"bundle-a","attributes":{"name":"Alpha","identifier":"com.example.a","platform":"IOS","seedId":"seed-a"}}
	]}`
	const secondPage = `{"data":[
		{"type":"bundleIds","id":"bundle-m","attributes":{"name":"Bravo","identifier":"com.example.m","platform":"IOS","seedId":"seed-m"}},
		{"type":"bundleIds","id":"bundle-b","attributes":{"name":"Beta","identifier":"com.example.b","platform":"MAC_OS","seedId":"seed-b"}}
	]}`
	tests := []struct {
		name string
		sort string
		want []string
	}{
		{name: "descending identifier", sort: "-identifier", want: []string{"bundle-z", "bundle-m", "bundle-b", "bundle-a"}},
		{name: "multi-key platform then descending name", sort: "platform,-name", want: []string{"bundle-m", "bundle-a", "bundle-z", "bundle-b"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := newTestServerClient(t, func(w http.ResponseWriter, req *http.Request) {
				requests++
				if req.URL.Query().Get("sort") != test.sort {
					t.Fatalf("request %d sort = %q, want %q", requests, req.URL.Query().Get("sort"), test.sort)
				}
				if req.URL.Query().Get("filter[identifier]") == "" {
					t.Fatalf("request %d missing filter[identifier]", requests)
				}
				assertAuthorized(t, req)
				w.Header().Set("Content-Type", "application/json")
				if requests == 1 {
					_, _ = io.WriteString(w, firstPage)
					return
				}
				_, _ = io.WriteString(w, secondPage)
			})

			resp, err := client.GetBundleIDs(
				context.Background(),
				WithBundleIDsFilterIdentifier(rawIdentifierFilter),
				WithBundleIDsSort(test.sort),
			)
			if err != nil {
				t.Fatalf("GetBundleIDs() error: %v", err)
			}
			if requests != 2 {
				t.Fatalf("expected two split requests, got %d", requests)
			}
			if got := bundleIDResourceIDs(resp.Data); !slices.Equal(got, test.want) {
				t.Fatalf("bundle ID order = %v, want %v", got, test.want)
			}
		})
	}
}

func TestGetBundleIDs_DeduplicatesSplitIdentifierFilterData(t *testing.T) {
	identifiers := make([]string, 0, 250)
	for i := 0; i < 250; i++ {
		identifiers = append(identifiers, fmt.Sprintf("com.example.%012d", i))
	}
	rawIdentifierFilter := strings.Join(identifiers, ",")

	requests := 0
	client := newTestServerClient(t, func(w http.ResponseWriter, req *http.Request) {
		requests++
		assertAuthorized(t, req)
		if req.URL.Query().Get("filter[identifier]") == "" {
			t.Fatal("expected split identifier filter")
		}
		w.Header().Set("Content-Type", "application/json")
		if requests == 1 {
			_, _ = io.WriteString(w, `{"data":[
			{"type":"bundleIds","id":"bundle-z","attributes":{"name":"Zulu","identifier":"com.example.z","platform":"MAC_OS"}},
			{"type":"bundleIds","id":"bundle-a","attributes":{"name":"Original","identifier":"com.example.a","platform":"IOS"}}
		]}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[
			{"type":"bundleIds","id":"bundle-a","attributes":{"name":"Duplicate","identifier":"com.example.a","platform":"IOS"}},
			{"type":"bundleIds","id":"bundle-m","attributes":{"name":"Bravo","identifier":"com.example.m","platform":"IOS"}}
		]}`)
	})

	resp, err := client.GetBundleIDs(
		context.Background(),
		WithBundleIDsFilterIdentifier(rawIdentifierFilter),
		WithBundleIDsSort("name"),
	)
	if err != nil {
		t.Fatalf("GetBundleIDs() error: %v", err)
	}
	if got := bundleIDResourceIDs(resp.Data); !slices.Equal(got, []string{"bundle-m", "bundle-a", "bundle-z"}) {
		t.Fatalf("bundle ID order = %v, want stable deduplicated order", got)
	}
	if len(resp.Data) != 3 || resp.Data[1].Attributes.Name != "Original" {
		t.Fatalf("deduplicated data = %+v, want first-seen bundle-a resource", resp.Data)
	}
}

func TestGetBundleIDs_RejectsSplitWhenFixedQueryExceedsURLLimit(t *testing.T) {
	identifiers := []string{"com.example.a", "com.example.b"}
	names := make([]string, 0, 300)
	for i := 0; i < 300; i++ {
		names = append(names, fmt.Sprintf("name-%03d-%s", i, strings.Repeat("x", 12)))
	}
	client := newTestClient(
		t, func(req *http.Request) {
			t.Fatalf("fixed query overhead should be rejected before HTTP: %s", req.URL.String())
		},
		jsonResponse(http.StatusOK, `{"data":[]}`),
	)

	_, err := client.GetBundleIDs(
		context.Background(),
		WithBundleIDsFilterIdentifier(strings.Join(identifiers, ",")),
		WithBundleIDsFilterNames(names),
	)
	if err == nil || !strings.Contains(err.Error(), "cannot split bundleIds identifier filter") || !strings.Contains(err.Error(), "3900") {
		t.Fatalf("GetBundleIDs() error = %v, want clear URL-capacity error", err)
	}
}

func bundleIDResourceIDs(resources []Resource[BundleIDAttributes]) []string {
	ids := make([]string, 0, len(resources))
	for _, resource := range resources {
		ids = append(ids, resource.ID)
	}
	return ids
}

func TestGetBundleIDs_RejectsSplitSortWhenSparseFieldsOmitSortField(t *testing.T) {
	identifiers := make([]string, 0, 250)
	for i := 0; i < 250; i++ {
		identifiers = append(identifiers, fmt.Sprintf("com.example.%012d", i))
	}
	client := newTestClient(
		t, func(req *http.Request) {
			t.Fatalf("sparse split sort should be rejected before HTTP: %s", req.URL.String())
		},
		jsonResponse(http.StatusOK, `{"data":[]}`),
	)

	_, err := client.GetBundleIDs(
		context.Background(),
		WithBundleIDsFilterIdentifier(strings.Join(identifiers, ",")),
		WithBundleIDsSort("platform,-name"),
		WithBundleIDsFields([]string{"name", "identifier"}),
	)
	if err == nil || !strings.Contains(err.Error(), `fields[bundleIds] omits "platform"`) {
		t.Fatalf("GetBundleIDs() error = %v, want sparse sort validation error", err)
	}
}

func TestCreateBundleID_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"bundleIds","id":"b1","attributes":{"name":"Demo","identifier":"com.example.demo","platform":"UNIVERSAL"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/bundleIds" {
			t.Fatalf("expected path /v1/bundleIds, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BundleIDCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBundleIds {
			t.Fatalf("expected type bundleIds, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Identifier != "com.example.demo" {
			t.Fatalf("expected identifier com.example.demo, got %q", payload.Data.Attributes.Identifier)
		}
		if payload.Data.Attributes.Platform != BundleIDPlatformUniversal {
			t.Fatalf("expected platform UNIVERSAL, got %q", payload.Data.Attributes.Platform)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := BundleIDCreateAttributes{
		Name:       "Demo",
		Identifier: "com.example.demo",
		Platform:   BundleIDPlatformUniversal,
	}
	if _, err := client.CreateBundleID(context.Background(), attrs); err != nil {
		t.Fatalf("CreateBundleID() error: %v", err)
	}
}

func TestUpdateBundleID_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"bundleIds","id":"b1","attributes":{"name":"Updated","identifier":"com.example.demo","platform":"IOS"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/bundleIds/b1" {
			t.Fatalf("expected path /v1/bundleIds/b1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BundleIDUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBundleIds {
			t.Fatalf("expected type bundleIds, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "b1" {
			t.Fatalf("expected id b1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Name != "Updated" {
			t.Fatalf("expected name Updated, got %v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := BundleIDUpdateAttributes{Name: "Updated"}
	if _, err := client.UpdateBundleID(context.Background(), "b1", attrs); err != nil {
		t.Fatalf("UpdateBundleID() error: %v", err)
	}
}

func TestCreateMerchantID_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"merchantIds","id":"m1","attributes":{"name":"Example","identifier":"merchant.com.example"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/merchantIds" {
			t.Fatalf("expected path /v1/merchantIds, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload MerchantIDCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeMerchantIds {
			t.Fatalf("expected type merchantIds, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Identifier != "merchant.com.example" {
			t.Fatalf("expected identifier merchant.com.example, got %q", payload.Data.Attributes.Identifier)
		}
		if payload.Data.Attributes.Name != "Example" {
			t.Fatalf("expected name Example, got %q", payload.Data.Attributes.Name)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := MerchantIDCreateAttributes{
		Name:       "Example",
		Identifier: "merchant.com.example",
	}
	if _, err := client.CreateMerchantID(context.Background(), attrs); err != nil {
		t.Fatalf("CreateMerchantID() error: %v", err)
	}
}

func TestUpdateMerchantID_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"merchantIds","id":"m1","attributes":{"name":"Updated","identifier":"merchant.com.example"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/merchantIds/m1" {
			t.Fatalf("expected path /v1/merchantIds/m1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload MerchantIDUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeMerchantIds {
			t.Fatalf("expected type merchantIds, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "m1" {
			t.Fatalf("expected id m1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Name == nil || *payload.Data.Attributes.Name != "Updated" {
			t.Fatalf("expected name Updated, got %v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	name := "Updated"
	attrs := MerchantIDUpdateAttributes{Name: &name}
	if _, err := client.UpdateMerchantID(context.Background(), "m1", attrs); err != nil {
		t.Fatalf("UpdateMerchantID() error: %v", err)
	}
}

func TestCreateBundleIDCapability_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"bundleIdCapabilities","id":"cap1","attributes":{"capabilityType":"ICLOUD"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/bundleIdCapabilities" {
			t.Fatalf("expected path /v1/bundleIdCapabilities, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BundleIDCapabilityCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBundleIdCapabilities {
			t.Fatalf("expected type bundleIdCapabilities, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.CapabilityType != "ICLOUD" {
			t.Fatalf("expected capability ICLOUD, got %q", payload.Data.Attributes.CapabilityType)
		}
		if len(payload.Data.Attributes.Settings) != 1 || payload.Data.Attributes.Settings[0].Key != "ICLOUD_VERSION" {
			t.Fatalf("expected ICLOUD_VERSION setting, got %+v", payload.Data.Attributes.Settings)
		}
		options := payload.Data.Attributes.Settings[0].Options
		if len(options) != 1 || options[0].Key != "XCODE_6" || options[0].Enabled == nil || !*options[0].Enabled {
			t.Fatalf("expected enabled XCODE_6 option, got %+v", options)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.BundleID == nil {
			t.Fatalf("expected bundleId relationship")
		}
		if payload.Data.Relationships.BundleID.Data.ID != "b1" {
			t.Fatalf("expected bundleId b1, got %q", payload.Data.Relationships.BundleID.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	enabled := true
	attrs := BundleIDCapabilityCreateAttributes{
		CapabilityType: "ICLOUD",
		Settings: []CapabilitySetting{
			{
				Key: "ICLOUD_VERSION",
				Options: []CapabilityOption{
					{Key: "XCODE_6", Enabled: &enabled},
				},
			},
		},
	}
	if _, err := client.CreateBundleIDCapability(context.Background(), "b1", attrs); err != nil {
		t.Fatalf("CreateBundleIDCapability() error: %v", err)
	}
}

func TestUpdateBundleIDCapability_UsesPatchPath(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"bundleIdCapabilities","id":"cap1","attributes":{"capabilityType":"ICLOUD","settings":[{"key":"ICLOUD_VERSION","options":[{"key":"XCODE_6","enabled":true}]}]}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/bundleIdCapabilities/cap1" {
			t.Fatalf("expected path /v1/bundleIdCapabilities/cap1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BundleIDCapabilityUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBundleIdCapabilities {
			t.Fatalf("expected type bundleIdCapabilities, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "cap1" {
			t.Fatalf("expected id cap1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil {
			t.Fatalf("expected attributes to be non-nil")
		}
		if len(payload.Data.Attributes.Settings) != 1 {
			t.Fatalf("expected 1 setting, got %d", len(payload.Data.Attributes.Settings))
		}
		if payload.Data.Attributes.Settings[0].Key != "ICLOUD_VERSION" {
			t.Fatalf("expected setting key ICLOUD_VERSION, got %q", payload.Data.Attributes.Settings[0].Key)
		}
		if len(payload.Data.Attributes.Settings[0].Options) != 1 {
			t.Fatalf("expected 1 option, got %d", len(payload.Data.Attributes.Settings[0].Options))
		}
		if payload.Data.Attributes.Settings[0].Options[0].Key != "XCODE_6" {
			t.Fatalf("expected option key XCODE_6, got %q", payload.Data.Attributes.Settings[0].Options[0].Key)
		}
		if payload.Data.Attributes.Settings[0].Options[0].Enabled == nil || !*payload.Data.Attributes.Settings[0].Options[0].Enabled {
			t.Fatalf("expected option enabled true")
		}
		assertAuthorized(t, req)
	}, response)

	enabled := true
	attrs := BundleIDCapabilityUpdateAttributes{
		Settings: []CapabilitySetting{
			{
				Key: "ICLOUD_VERSION",
				Options: []CapabilityOption{
					{Key: "XCODE_6", Enabled: &enabled},
				},
			},
		},
	}
	resp, err := client.UpdateBundleIDCapability(context.Background(), "cap1", attrs)
	if err != nil {
		t.Fatalf("UpdateBundleIDCapability() error: %v", err)
	}
	if resp.Data.ID != "cap1" {
		t.Fatalf("expected response id cap1, got %q", resp.Data.ID)
	}
}

func TestUpdateBundleIDCapability_RequiresID(t *testing.T) {
	called := false
	client := newTestClient(t, func(req *http.Request) {
		called = true
	}, jsonResponse(http.StatusOK, `{"data":{"type":"bundleIdCapabilities","id":"cap1"}}`))

	_, err := client.UpdateBundleIDCapability(context.Background(), "   ", BundleIDCapabilityUpdateAttributes{
		CapabilityType: "ICLOUD",
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if called {
		t.Fatal("expected request not to be sent")
	}
}

func TestCreateCertificate_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"c1","attributes":{"name":"Cert","certificateType":"IOS_DISTRIBUTION"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/certificates" {
			t.Fatalf("expected path /v1/certificates, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		if strings.Contains(string(body), `"relationships"`) {
			t.Fatalf("expected relationships member to be omitted, got %s", body)
		}
		var payload CertificateCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeCertificates {
			t.Fatalf("expected type certificates, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.CertificateType != "IOS_DISTRIBUTION" {
			t.Fatalf("expected certificate type IOS_DISTRIBUTION, got %q", payload.Data.Attributes.CertificateType)
		}
		if payload.Data.Attributes.CSRContent != "CSR_CONTENT" {
			t.Fatalf("expected csr content, got %q", payload.Data.Attributes.CSRContent)
		}
		if payload.Data.Relationships != nil {
			t.Fatalf("expected relationships to be omitted, got %#v", payload.Data.Relationships)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateCertificate(context.Background(), "CSR_CONTENT", "IOS_DISTRIBUTION"); err != nil {
		t.Fatalf("CreateCertificate() error: %v", err)
	}
}

func TestCreateCertificate_WithIdentifierRelationship(t *testing.T) {
	tests := []struct {
		name              string
		certificateType   string
		option            CertificateCreateOption
		wantRelationships CertificateCreateRelationships
	}{
		{
			name:              "pass type ID",
			certificateType:   "PASS_TYPE_ID",
			option:            WithCertificatePassTypeID(" pass-123 "),
			wantRelationships: CertificateCreateRelationships{PassTypeID: &Relationship{Data: ResourceData{Type: ResourceTypePassTypeIds, ID: "pass-123"}}},
		},
		{
			name:              "merchant ID",
			certificateType:   "APPLE_PAY_MERCHANT_IDENTITY",
			option:            WithCertificateMerchantID(" merchant-123 "),
			wantRelationships: CertificateCreateRelationships{MerchantID: &Relationship{Data: ResourceData{Type: ResourceTypeMerchantIds, ID: "merchant-123"}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			response := jsonResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"c1","attributes":{"certificateType":"`+tc.certificateType+`"}}}`)
			client := newTestClient(t, func(req *http.Request) {
				if req.Method != http.MethodPost || req.URL.Path != "/v1/certificates" {
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
				var payload CertificateCreateRequest
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatalf("decode body error: %v", err)
				}
				if payload.Data.Attributes.CertificateType != tc.certificateType {
					t.Fatalf("certificate type = %q, want %q", payload.Data.Attributes.CertificateType, tc.certificateType)
				}
				if payload.Data.Relationships == nil || !reflect.DeepEqual(*payload.Data.Relationships, tc.wantRelationships) {
					t.Fatalf("relationships = %#v, want %#v", payload.Data.Relationships, tc.wantRelationships)
				}
				assertAuthorized(t, req)
			}, response)

			if _, err := client.CreateCertificate(context.Background(), "CSR_CONTENT", tc.certificateType, tc.option); err != nil {
				t.Fatalf("CreateCertificate() error: %v", err)
			}
		})
	}
}

func TestUpdateCertificate_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"certificates","id":"c1","attributes":{"name":"Cert","certificateType":"IOS_DISTRIBUTION","activated":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/certificates/c1" {
			t.Fatalf("expected path /v1/certificates/c1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload CertificateUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeCertificates {
			t.Fatalf("expected type certificates, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "c1" {
			t.Fatalf("expected id c1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Activated == nil || !*payload.Data.Attributes.Activated {
			t.Fatalf("expected activated true, got %+v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	activated := true
	attrs := CertificateUpdateAttributes{Activated: &activated}
	if _, err := client.UpdateCertificate(context.Background(), "c1", attrs); err != nil {
		t.Fatalf("UpdateCertificate() error: %v", err)
	}
}

func TestGetProfile_SendsRequestVariants(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name      string
		wantQuery string
		call      func(*Client) error
	}{
		{
			name: "without include",
			call: func(c *Client) error {
				_, err := c.GetProfile(ctx, "p1")
				return err
			},
		},
		{
			name:      "with include",
			wantQuery: "bundleId,certificates",
			call: func(c *Client) error {
				_, err := c.GetProfile(ctx, "p1", WithProfilesInclude([]string{"bundleId", "certificates"}))
				return err
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			response := jsonResponse(http.StatusOK, `{"data":{"type":"profiles","id":"p1","attributes":{"name":"Profile","profileType":"IOS_APP_DEVELOPMENT"}}}`)
			client := newTestClient(t, func(req *http.Request) {
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				if req.URL.Path != "/v1/profiles/p1" {
					t.Fatalf("expected path /v1/profiles/p1, got %s", req.URL.Path)
				}
				if tt.wantQuery != "" && req.URL.Query().Get("include") != tt.wantQuery {
					t.Fatalf("expected include=%s, got %q", tt.wantQuery, req.URL.Query().Get("include"))
				}
				assertAuthorized(t, req)
			}, response)

			if err := tt.call(client); err != nil {
				t.Fatalf("GetProfile() error: %v", err)
			}
		})
	}
}

func TestGetProfileRelatedResources_SendsRequest(t *testing.T) {
	ctx := context.Background()
	nextCerts := "https://api.appstoreconnect.apple.com/v1/profiles/p1/certificates?cursor=abc"
	nextDevices := "https://api.appstoreconnect.apple.com/v1/profiles/p1/devices?cursor=abc"

	tests := []struct {
		name     string
		response string
		check    func(*testing.T, *http.Request)
		call     func(*Client) error
	}{
		{
			name:     "GetProfileCertificates",
			response: `{"data":[{"type":"certificates","id":"c1","attributes":{"name":"Cert","certificateType":"IOS_DISTRIBUTION"}}]}`,
			check: func(t *testing.T, req *http.Request) {
				t.Helper()
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				if req.URL.Path != "/v1/profiles/p1/certificates" {
					t.Fatalf("expected path /v1/profiles/p1/certificates, got %s", req.URL.Path)
				}
				if req.URL.Query().Get("limit") != "5" {
					t.Fatalf("expected limit=5, got %q", req.URL.Query().Get("limit"))
				}
			},
			call: func(c *Client) error {
				_, err := c.GetProfileCertificates(ctx, "p1", Limit[ProfileCertificatesOption](5))
				return err
			},
		},
		{
			name:     "GetProfileCertificates next URL",
			response: `{"data":[]}`,
			check: func(t *testing.T, req *http.Request) {
				t.Helper()
				if req.URL.String() != nextCerts {
					t.Fatalf("expected next URL %q, got %q", nextCerts, req.URL.String())
				}
			},
			call: func(c *Client) error {
				_, err := c.GetProfileCertificates(ctx, "p1", Limit[ProfileCertificatesOption](5), NextURL[ProfileCertificatesOption](nextCerts))
				return err
			},
		},
		{
			name:     "GetProfileDevices",
			response: `{"data":[{"type":"devices","id":"d1","attributes":{"name":"Device","platform":"IOS","udid":"UDID","status":"ENABLED"}}]}`,
			check: func(t *testing.T, req *http.Request) {
				t.Helper()
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				if req.URL.Path != "/v1/profiles/p1/devices" {
					t.Fatalf("expected path /v1/profiles/p1/devices, got %s", req.URL.Path)
				}
				if req.URL.Query().Get("limit") != "10" {
					t.Fatalf("expected limit=10, got %q", req.URL.Query().Get("limit"))
				}
			},
			call: func(c *Client) error {
				_, err := c.GetProfileDevices(ctx, "p1", Limit[ProfileDevicesOption](10))
				return err
			},
		},
		{
			name:     "GetProfileDevices next URL",
			response: `{"data":[]}`,
			check: func(t *testing.T, req *http.Request) {
				t.Helper()
				if req.URL.String() != nextDevices {
					t.Fatalf("expected next URL %q, got %q", nextDevices, req.URL.String())
				}
			},
			call: func(c *Client) error {
				_, err := c.GetProfileDevices(ctx, "p1", Limit[ProfileDevicesOption](10), NextURL[ProfileDevicesOption](nextDevices))
				return err
			},
		},
		{
			name:     "GetProfileCertificatesRelationships",
			response: `{"data":[{"type":"certificates","id":"c1"}]}`,
			check: func(t *testing.T, req *http.Request) {
				t.Helper()
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				if req.URL.Path != "/v1/profiles/p1/relationships/certificates" {
					t.Fatalf("expected path /v1/profiles/p1/relationships/certificates, got %s", req.URL.Path)
				}
				if req.URL.Query().Get("limit") != "2" {
					t.Fatalf("expected limit=2, got %q", req.URL.Query().Get("limit"))
				}
			},
			call: func(c *Client) error {
				_, err := c.GetProfileCertificatesRelationships(ctx, "p1", Limit[LinkagesOption](2))
				return err
			},
		},
		{
			name:     "GetProfileDevicesRelationships",
			response: `{"data":[{"type":"devices","id":"d1"}]}`,
			check: func(t *testing.T, req *http.Request) {
				t.Helper()
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				if req.URL.Path != "/v1/profiles/p1/relationships/devices" {
					t.Fatalf("expected path /v1/profiles/p1/relationships/devices, got %s", req.URL.Path)
				}
				if req.URL.Query().Get("limit") != "3" {
					t.Fatalf("expected limit=3, got %q", req.URL.Query().Get("limit"))
				}
			},
			call: func(c *Client) error {
				_, err := c.GetProfileDevicesRelationships(ctx, "p1", Limit[LinkagesOption](3))
				return err
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			client := newTestClient(t, func(req *http.Request) {
				tt.check(t, req)
				assertAuthorized(t, req)
			}, jsonResponse(http.StatusOK, tt.response))

			if err := tt.call(client); err != nil {
				t.Fatalf("%s() error: %v", tt.name, err)
			}
		})
	}
}

func TestCreateProfile_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"profiles","id":"p1","attributes":{"name":"Profile","profileType":"IOS_APP_DEVELOPMENT"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/profiles" {
			t.Fatalf("expected path /v1/profiles, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload ProfileCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeProfiles {
			t.Fatalf("expected type profiles, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.ProfileType != "IOS_APP_DEVELOPMENT" {
			t.Fatalf("expected profile type IOS_APP_DEVELOPMENT, got %q", payload.Data.Attributes.ProfileType)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.BundleID == nil {
			t.Fatalf("expected bundleId relationship")
		}
		if payload.Data.Relationships.BundleID.Data.ID != "b1" {
			t.Fatalf("expected bundleId b1, got %q", payload.Data.Relationships.BundleID.Data.ID)
		}
		if payload.Data.Relationships.Certificates == nil || len(payload.Data.Relationships.Certificates.Data) != 2 {
			t.Fatalf("expected 2 certificate relationships")
		}
		if payload.Data.Relationships.Devices == nil || len(payload.Data.Relationships.Devices.Data) != 1 {
			t.Fatalf("expected 1 device relationship")
		}
		assertAuthorized(t, req)
	}, response)

	attrs := ProfileCreateAttributes{
		Name:        "Profile",
		ProfileType: "IOS_APP_DEVELOPMENT",
	}
	if _, err := client.CreateProfile(context.Background(), attrs, "b1", []string{"c1", "c2"}, []string{"d1"}); err != nil {
		t.Fatalf("CreateProfile() error: %v", err)
	}
}

func TestUpdateUser_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"users","id":"user-1","attributes":{"username":"user@example.com","roles":["ADMIN"],"allAppsVisible":false,"provisioningAllowed":false}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/users/user-1" {
			t.Fatalf("expected path /v1/users/user-1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("failed to read request: %v", err)
		}
		var payload UserUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeUsers {
			t.Fatalf("expected type users, got %s", payload.Data.Type)
		}
		if payload.Data.ID != "user-1" {
			t.Fatalf("expected id user-1, got %s", payload.Data.ID)
		}
		if payload.Data.Attributes == nil {
			t.Fatalf("expected attributes to be set")
		}
		if len(payload.Data.Attributes.Roles) != 1 || payload.Data.Attributes.Roles[0] != "ADMIN" {
			t.Fatalf("unexpected roles: %+v", payload.Data.Attributes.Roles)
		}
		if payload.Data.Attributes.AllAppsVisible == nil || *payload.Data.Attributes.AllAppsVisible {
			t.Fatalf("expected allAppsVisible=false, got %+v", payload.Data.Attributes.AllAppsVisible)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.VisibleApps == nil {
			t.Fatal("expected visibleApps relationships")
		}
		visibleApps := payload.Data.Relationships.VisibleApps.Data
		if len(visibleApps) != 2 {
			t.Fatalf("expected 2 visibleApps relationships, got %d", len(visibleApps))
		}
		if visibleApps[0].Type != ResourceTypeApps || visibleApps[0].ID != "app-2" {
			t.Fatalf("unexpected first visibleApps relationship: %+v", visibleApps[0])
		}
		if visibleApps[1].Type != ResourceTypeApps || visibleApps[1].ID != "app-1" {
			t.Fatalf("unexpected second visibleApps relationship: %+v", visibleApps[1])
		}
		assertAuthorized(t, req)
	}, response)

	allAppsVisible := false
	if _, err := client.UpdateUser(context.Background(), "user-1", UserUpdateAttributes{
		Roles:          []string{"ADMIN"},
		AllAppsVisible: &allAppsVisible,
	}, []string{" app-2 ", "app-1"}); err != nil {
		t.Fatalf("UpdateUser() error: %v", err)
	}
}

func TestUpdateUser_OmitsVisibleAppsWhenEmpty(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"users","id":"user-1","attributes":{"username":"user@example.com","roles":["ADMIN"],"allAppsVisible":true,"provisioningAllowed":false}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/users/user-1" {
			t.Fatalf("expected path /v1/users/user-1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("failed to read request: %v", err)
		}
		var payload UserUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Attributes == nil {
			t.Fatal("expected attributes to be set")
		}
		if payload.Data.Attributes.AllAppsVisible != nil {
			t.Fatalf("expected allAppsVisible to be omitted, got %+v", payload.Data.Attributes.AllAppsVisible)
		}
		if payload.Data.Relationships != nil {
			t.Fatalf("expected relationships to be omitted, got %+v", payload.Data.Relationships)
		}
		var envelope struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatalf("failed to decode request envelope: %v", err)
		}
		if _, ok := envelope.Data["relationships"]; ok {
			t.Fatalf("expected relationships key to be omitted, got %s", body)
		}
		var attributes map[string]json.RawMessage
		if err := json.Unmarshal(envelope.Data["attributes"], &attributes); err != nil {
			t.Fatalf("failed to decode request attributes: %v", err)
		}
		if _, ok := attributes["allAppsVisible"]; ok {
			t.Fatalf("expected allAppsVisible key to be omitted, got %s", body)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.UpdateUser(context.Background(), "user-1", UserUpdateAttributes{
		Roles: []string{"ADMIN"},
	}, []string{" ", ""}); err != nil {
		t.Fatalf("UpdateUser() error: %v", err)
	}
}

func TestCreateUserInvitation_WithVisibleApps(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"userInvitations","id":"invite-1","attributes":{"email":"user@example.com","roles":["ADMIN"],"allAppsVisible":false,"provisioningAllowed":false}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/userInvitations" {
			t.Fatalf("expected path /v1/userInvitations, got %s", req.URL.Path)
		}
		var payload UserInvitationCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeUserInvitations {
			t.Fatalf("expected type userInvitations, got %s", payload.Data.Type)
		}
		if payload.Data.Attributes.Email != "user@example.com" {
			t.Fatalf("expected email user@example.com, got %s", payload.Data.Attributes.Email)
		}
		if len(payload.Data.Attributes.Roles) != 1 || payload.Data.Attributes.Roles[0] != "ADMIN" {
			t.Fatalf("unexpected roles: %+v", payload.Data.Attributes.Roles)
		}
		if payload.Data.Attributes.AllAppsVisible == nil || *payload.Data.Attributes.AllAppsVisible {
			t.Fatalf("expected allAppsVisible=false, got %+v", payload.Data.Attributes.AllAppsVisible)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.VisibleApps == nil {
			t.Fatalf("expected visibleApps relationships")
		}
		if len(payload.Data.Relationships.VisibleApps.Data) != 2 {
			t.Fatalf("expected 2 visibleApps relationships, got %d", len(payload.Data.Relationships.VisibleApps.Data))
		}
		if payload.Data.Relationships.VisibleApps.Data[0].Type != ResourceTypeApps {
			t.Fatalf("unexpected relationship type: %s", payload.Data.Relationships.VisibleApps.Data[0].Type)
		}
		assertAuthorized(t, req)
	}, response)

	userAllAppsVisible := false
	userAttrs := UserInvitationCreateAttributes{
		Email:          "user@example.com",
		Roles:          []string{"ADMIN"},
		AllAppsVisible: &userAllAppsVisible,
	}
	if _, err := client.CreateUserInvitation(context.Background(), userAttrs, []string{"app-1", "app-2"}); err != nil {
		t.Fatalf("CreateUserInvitation() error: %v", err)
	}
}

func TestAddUserVisibleApps_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, ``)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/users/user-1/relationships/visibleApps" {
			t.Fatalf("expected path /v1/users/user-1/relationships/visibleApps, got %s", req.URL.Path)
		}
		var payload RelationshipRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if len(payload.Data) != 2 {
			t.Fatalf("expected 2 relationships, got %d", len(payload.Data))
		}
		if payload.Data[0].Type != ResourceTypeApps || payload.Data[0].ID != "app-1" {
			t.Fatalf("unexpected relationship[0]: %+v", payload.Data[0])
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.AddUserVisibleApps(context.Background(), "user-1", []string{"app-1", "app-2"}); err != nil {
		t.Fatalf("AddUserVisibleApps() error: %v", err)
	}
}

func TestRemoveUserVisibleApps_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, ``)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodDelete {
			t.Fatalf("expected DELETE, got %s", req.Method)
		}
		if req.URL.Path != "/v1/users/user-1/relationships/visibleApps" {
			t.Fatalf("expected path /v1/users/user-1/relationships/visibleApps, got %s", req.URL.Path)
		}
		var payload RelationshipRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if len(payload.Data) != 1 {
			t.Fatalf("expected 1 relationship, got %d", len(payload.Data))
		}
		if payload.Data[0].Type != ResourceTypeApps || payload.Data[0].ID != "app-1" {
			t.Fatalf("unexpected relationship: %+v", payload.Data[0])
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.RemoveUserVisibleApps(context.Background(), "user-1", []string{"app-1"}); err != nil {
		t.Fatalf("RemoveUserVisibleApps() error: %v", err)
	}
}

func TestUpdateDevice_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"devices","id":"device-1","attributes":{"name":"Updated iPhone","status":"DISABLED"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/devices/device-1" {
			t.Fatalf("expected path /v1/devices/device-1, got %s", req.URL.Path)
		}
		var payload DeviceUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeDevices {
			t.Fatalf("expected type devices, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "device-1" {
			t.Fatalf("expected id device-1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil {
			t.Fatalf("expected attributes to be set")
		}
		if payload.Data.Attributes.Name == nil || *payload.Data.Attributes.Name != "Updated iPhone" {
			t.Fatalf("expected name Updated iPhone, got %+v", payload.Data.Attributes.Name)
		}
		if payload.Data.Attributes.Status == nil || *payload.Data.Attributes.Status != DeviceStatusDisabled {
			t.Fatalf("expected status DISABLED, got %+v", payload.Data.Attributes.Status)
		}
		assertAuthorized(t, req)
	}, response)

	status := DeviceStatusDisabled
	name := "Updated iPhone"
	if _, err := client.UpdateDevice(context.Background(), "device-1", DeviceUpdateAttributes{
		Name:   &name,
		Status: &status,
	}); err != nil {
		t.Fatalf("UpdateDevice() error: %v", err)
	}
}

func TestGetCiWorkflowRawPreservesUnknownFields(t *testing.T) {
	body := `{"data":{"type":"ciWorkflows","id":"wf-1","attributes":{"name":"Deploy","clean":false,"isEnabled":false,"unknownFutureField":{"nested":true}}}}`
	response := jsonResponse(http.StatusOK, body)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciWorkflows/wf-1" {
			t.Fatalf("expected path /v1/ciWorkflows/wf-1, got %s", req.URL.Path)
		}
		if include := req.URL.Query().Get("include"); include != "product,repository" {
			t.Fatalf("expected include=product,repository, got %q", include)
		}
		assertAuthorized(t, req)
	}, response)

	got, err := client.GetCiWorkflowRaw(context.Background(), "wf-1", "product", "repository")
	if err != nil {
		t.Fatalf("GetCiWorkflowRaw() error: %v", err)
	}

	var decoded struct {
		Data struct {
			Attributes map[string]json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("decode raw workflow: %v", err)
	}
	for _, key := range []string{"clean", "isEnabled", "unknownFutureField"} {
		if _, ok := decoded.Data.Attributes[key]; !ok {
			t.Fatalf("expected attribute %q to survive the raw read, got %v", key, decoded.Data.Attributes)
		}
	}
}

func TestCreateCiWorkflowRawPreservesDisabledState(t *testing.T) {
	body := `{"data":{"type":"ciWorkflows","id":"wf-copy","attributes":{"name":"Nightly","isEnabled":false,"unknownFutureField":true}}}`
	response := jsonResponse(http.StatusCreated, body)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ciWorkflows" {
			t.Fatalf("expected path /v1/ciWorkflows, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	got, err := client.CreateCiWorkflowRaw(context.Background(), json.RawMessage(`{"data":{"type":"ciWorkflows"}}`))
	if err != nil {
		t.Fatalf("CreateCiWorkflowRaw() error: %v", err)
	}

	var decoded struct {
		Data struct {
			Attributes map[string]json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("decode raw create response: %v", err)
	}
	var enabled *bool
	if err := json.Unmarshal(decoded.Data.Attributes["isEnabled"], &enabled); err != nil {
		t.Fatalf("decode isEnabled: %v", err)
	}
	if enabled == nil || *enabled {
		t.Fatalf("expected isEnabled=false, got %s", decoded.Data.Attributes["isEnabled"])
	}
	for _, key := range []string{"isEnabled", "unknownFutureField"} {
		if _, ok := decoded.Data.Attributes[key]; !ok {
			t.Fatalf("expected attribute %q to survive the raw create response, got %v", key, decoded.Data.Attributes)
		}
	}
}
