package asc

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestCollectionResponsesKeepEnvelopeFields(t *testing.T) {
	const (
		meta  = `"meta":{"paging":{"total":1,"limit":1}}`
		links = `"links":{"self":"https://api.appstoreconnect.apple.com/v1/resource"}`
	)
	tests := map[string]struct {
		response PaginatedResponse
		body     string
	}{
		"null and omitted to-one linkage": {
			response: &ReviewSubmissionsResponse{},
			body: `{"data":[{"type":"reviewSubmissions","id":"sub-1","attributes":{"state":"READY_FOR_REVIEW"},"relationships":{
				"app":{` + links + `},
				"items":{` + links + `},
				"appStoreVersionForReview":{"data":null,` + links + `},
				"submittedByActor":{"data":{"type":"actors","id":"actor-1"}}
			}}],` + links + `,` + meta + `}`,
		},
		"app categories": {
			response: &AppCategoriesResponse{},
			body: `{"data":[{"type":"appCategories","id":"GAMES","attributes":{"platforms":["IOS"]},"relationships":{"parent":{"data":null}},` + links + `}],
				"included":[{"type":"appCategories","id":"GAMES_ACTION"}],` + links + `,` + meta + `}`,
		},
		"analytics report requests": {
			response: &AnalyticsReportRequestsResponse{},
			body: `{"data":[{"type":"analyticsReportRequests","id":"request-1","attributes":{"accessType":"ONGOING"},"relationships":{"reports":{"data":[]}},` + links + `}],
				"included":[{"type":"analyticsReports","id":"report-1"}],` + links + `,` + meta + `}`,
		},
		"scm repositories": {
			response: &ScmRepositoriesResponse{},
			body:     `{"data":[{"type":"scmRepositories","id":"repo-1","attributes":{}}],` + links + `,` + meta + `}`,
		},
		"scm pull requests": {
			response: &ScmPullRequestsResponse{},
			body: `{"data":[{"type":"scmPullRequests","id":"pull-1","attributes":{"title":"Fix"},` + links + `}],
				"included":[{"type":"scmRepositories","id":"repo-1"}],` + links + `,` + meta + `}`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(test.body), test.response); err != nil {
				t.Fatalf("decode: %v", err)
			}
			printed, err := json.Marshal(test.response)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			var got, want any
			if err := json.Unmarshal(printed, &got); err != nil {
				t.Fatalf("decode printed JSON: %v", err)
			}
			if err := json.Unmarshal([]byte(test.body), &want); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("printed %s\nwant %s", printed, test.body)
			}
		})
	}
}

func TestPaginateAllKeepsIncludedPlatformVersions(t *testing.T) {
	tests := []struct {
		dataType, includedType string
		newResponse            func() PaginatedResponse
	}{
		{"ciMacOsVersions", "ciXcodeVersions", func() PaginatedResponse { return &CiMacOsVersionsResponse{} }},
		{"ciXcodeVersions", "ciMacOsVersions", func() PaginatedResponse { return &CiXcodeVersionsResponse{} }},
	}
	for _, test := range tests {
		t.Run(test.dataType, func(t *testing.T) {
			page := func(id, next string) PaginatedResponse {
				response := test.newResponse()
				body := `{"data":[{"type":"` + test.dataType + `","id":"` + id + `"}],"included":[{"type":"` + test.includedType + `","id":"linked-` + id + `"}],"links":{"self":"page=` + id + `","next":"` + next + `"}}`
				if err := json.Unmarshal([]byte(body), response); err != nil {
					t.Fatalf("decode page: %v", err)
				}
				return response
			}
			all, err := PaginateAll(context.Background(), page("1", "page=2"), func(context.Context, string) (PaginatedResponse, error) {
				return page("2", ""), nil
			})
			if err != nil {
				t.Fatalf("PaginateAll: %v", err)
			}
			printed, err := json.Marshal(all)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			var got struct {
				Included []ResourceData `json:"included"`
			}
			if err := json.Unmarshal(printed, &got); err != nil {
				t.Fatalf("decode printed JSON: %v", err)
			}
			if len(got.Included) != 2 || got.Included[0].ID != "linked-1" || got.Included[1].ID != "linked-2" {
				t.Fatalf("included = %+v, want both pages (%s)", got.Included, printed)
			}
		})
	}
}
