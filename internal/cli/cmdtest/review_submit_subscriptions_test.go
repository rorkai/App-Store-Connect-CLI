package cmdtest

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func registerReviewSubmitPreflight(reg *asctest.Registry, openSubmissionsJSON string) {
	if openSubmissionsJSON == "" {
		openSubmissionsJSON = `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`
	}
	reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.3", "limit=10"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}]}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionSubmission"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US","description":"Description","keywords":"keyword","supportUrl":"https://example.com/support"}}]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", "filter[appStoreState]=READY_FOR_SALE,DEVELOPER_REMOVED_FROM_SALE,REMOVED_FROM_SALE", "filter[platform]=IOS", "limit=1"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", "filter[appVersionState]=READY_FOR_DISTRIBUTION", "filter[platform]=IOS", "limit=1"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	registerSubmitPreflightAppInfos(reg, completeAgeRatingAttributes)
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=UNRESOLVED_ISSUES,WAITING_FOR_REVIEW,IN_REVIEW", "include=appStoreVersionForReview", "limit=200"),
		asctest.JSON(http.StatusOK, openSubmissionsJSON))
}

func registerSingleSubscriptionCatalog(reg *asctest.Registry, subID, productID, name, subState, groupVersionState, subVersionState string) {
	reg.Register(asctest.GET("/v1/apps/app-1/subscriptionGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Starter"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/app-1/subscriptionGroups"}}`))
	reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/subscriptions", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptions","id":"`+subID+`","attributes":{"name":"`+name+`","productId":"`+productID+`","state":"`+subState+`","groupLevel":1}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/subscriptions"}}`))
	if groupVersionState != "" {
		reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/versions", "limit=200"),
			asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionGroupVersions","id":"gv-1","attributes":{"version":1,"state":"`+groupVersionState+`"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/versions"}}`))
	}
	if subVersionState != "" {
		reg.Register(asctest.GET("/v1/subscriptions/"+subID+"/versions", "limit=200"),
			asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionVersions","id":"sv-1","attributes":{"version":1,"state":"`+subVersionState+`"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptions/`+subID+`/versions"}}`))
	}
}

func registerDraftLookups(reg *asctest.Registry, draftID, itemsJSON string) {
	if draftID == "" {
		empty := `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`
		reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=READY_FOR_REVIEW", "include=appStoreVersionForReview", "limit=200"),
			asctest.JSON(http.StatusOK, empty))
		reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[state]=READY_FOR_REVIEW", "limit=200"),
			asctest.JSON(http.StatusOK, empty))
		return
	}
	draftList := `{"data":[{"type":"reviewSubmissions","id":"` + draftID + `","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"}}],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=READY_FOR_REVIEW", "include=appStoreVersionForReview", "limit=200"),
		asctest.JSON(http.StatusOK, draftList))
	reg.Register(asctest.GET("/v1/reviewSubmissions/"+draftID+"/items", "fields[reviewSubmissionItems]=state,appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"),
		asctest.JSON(http.StatusOK, itemsJSON))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[state]=READY_FOR_REVIEW", "limit=200"),
		asctest.JSON(http.StatusOK, draftList))
	reg.Register(asctest.GET("/v1/reviewSubmissions/"+draftID+"/items", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"),
		asctest.JSON(http.StatusOK, itemsJSON))
}

func registerSubmissionReadAndItems(reg *asctest.Registry, submissionID, itemsJSON string) {
	reg.Register(asctest.GET("/v1/reviewSubmissions/"+submissionID, "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"`+submissionID+`","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/"+submissionID+"/items", "fields[reviewSubmissionItems]=state,appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"),
		asctest.JSON(http.StatusOK, itemsJSON))
}

func reviewSubmissionItemJSON(itemID, relationship, resourceType, resourceID string) string {
	return `{"type":"reviewSubmissionItems","id":"` + itemID + `","attributes":{"state":"READY_FOR_REVIEW"},"relationships":{"appStoreVersion":{"data":null},"subscriptionGroupVersion":{"data":null},"subscriptionVersion":{"data":null},"` + relationship + `":{"data":{"type":"` + resourceType + `","id":"` + resourceID + `"}}}}`
}

func reviewSubmissionItemsCollectionJSON(submissionID string, items ...string) string {
	return `{"data":[` + strings.Join(items, ",") + `],"links":{"self":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions/` + submissionID + `/items"}}`
}

func reviewSubmissionItemCreateMatcher(submissionID, relationship, resourceType, resourceID string) asctest.Matcher {
	return asctest.POST("/v1/reviewSubmissionItems").JSONBody(
		`{"data":{"type":"reviewSubmissionItems","relationships":{"reviewSubmission":{"data":{"type":"reviewSubmissions","id":"` + submissionID + `"}},"` + relationship + `":{"data":{"type":"` + resourceType + `","id":"` + resourceID + `"}}}}}`,
	)
}

func reviewSubmissionItemCreatedResponse(itemID string) asctest.Responder {
	return asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissionItems","id":"`+itemID+`","attributes":{"state":"READY_FOR_REVIEW"}}}`)
}

// TestReviewSubmitWithSubscriptionsRequestWiringAndMixedNamed verifies:
// - repeatable --subscription-id and --subscription-group-id staging on a fresh submission
// - unapproved subscription group auto-staging subscriptionGroupVersions
// - group expansion skipping unready subscriptions while recording skip notices
// - mixed named=true (command line) and named=false (pre-staged draft item) in reviewItems
func TestReviewSubmitWithSubscriptionsRequestWiringAndMixedNamed(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		register       func(*asctest.Registry)
		wantSubmission string
		wantItems      []map[string]any
		wantStderr     []string
		rejectStderr   []string
	}{
		{
			name: "fresh submission stages repeatable subscription-id and subscription-group-id with named=true",
			args: []string{
				"--subscription-id", "sub-1",
				"--subscription-id", "com.example.annual",
				"--subscription-group-id", "group-2",
				"--confirm",
			},
			register: func(reg *asctest.Registry) {
				registerReviewSubmitPreflight(reg, "")
				registerDraftLookups(reg, "", "")

				reg.Register(asctest.GET("/v1/apps/app-1/subscriptionGroups", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[`+
						`{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Starter"}},`+
						`{"type":"subscriptionGroups","id":"group-2","attributes":{"referenceName":"Addons"}}`+
						`],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/app-1/subscriptionGroups"}}`))
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/subscriptions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[`+
						`{"type":"subscriptions","id":"sub-1","attributes":{"name":"Monthly","productId":"com.example.monthly","state":"READY_TO_SUBMIT","groupLevel":1}},`+
						`{"type":"subscriptions","id":"sub-2","attributes":{"name":"Annual","productId":"com.example.annual","state":"READY_TO_SUBMIT","groupLevel":2}}`+
						`],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/subscriptions"}}`))
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-2/subscriptions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[`+
						`{"type":"subscriptions","id":"sub-3","attributes":{"name":"Addon","productId":"com.example.addon","state":"READY_TO_SUBMIT","groupLevel":1}},`+
						`{"type":"subscriptions","id":"sub-4","attributes":{"name":"Unfinished","productId":"com.example.unfinished","state":"MISSING_METADATA","groupLevel":2}}`+
						`],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-2/subscriptions"}}`))
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/versions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionGroupVersions","id":"gv-1","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/versions"}}`))
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-2/versions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionGroupVersions","id":"gv-2","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-2/versions"}}`))
				reg.Register(asctest.GET("/v1/subscriptions/sub-1/versions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionVersions","id":"sv-1","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptions/sub-1/versions"}}`))
				reg.Register(asctest.GET("/v1/subscriptions/sub-2/versions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionVersions","id":"sv-2","attributes":{"version":1,"state":"READY_FOR_REVIEW"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptions/sub-2/versions"}}`))
				reg.Register(asctest.GET("/v1/subscriptions/sub-3/versions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionVersions","id":"sv-3","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptions/sub-3/versions"}}`))

				reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"),
					asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
				reg.Register(asctest.PATCH("/v1/appStoreVersions/version-1/relationships/build").JSONBody(`{"data":{"type":"builds","id":"build-1"}}`),
					asctest.JSON(http.StatusNoContent, ""))

				reg.Register(asctest.POST("/v1/reviewSubmissions").JSONBody(`{"data":{"type":"reviewSubmissions","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
				registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "appStoreVersion", "appStoreVersions", "version-1"), reviewSubmissionItemCreatedResponse("item-v"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionVersion", "subscriptionVersions", "sv-1"), reviewSubmissionItemCreatedResponse("item-sv1"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionVersion", "subscriptionVersions", "sv-2"), reviewSubmissionItemCreatedResponse("item-sv2"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-2"), reviewSubmissionItemCreatedResponse("item-gv2"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionVersion", "subscriptionVersions", "sv-3"), reviewSubmissionItemCreatedResponse("item-sv3"))

				registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new",
					reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
					reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"),
					reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
					reviewSubmissionItemJSON("item-sv2", "subscriptionVersion", "subscriptionVersions", "sv-2"),
					reviewSubmissionItemJSON("item-gv2", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-2"),
					reviewSubmissionItemJSON("item-sv3", "subscriptionVersion", "subscriptionVersions", "sv-3"),
				))
				registerReviewSubmitAttachedBuild(reg)
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/rs-new").JSONBody(`{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"submitted":true}}}`),
					asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"state":"WAITING_FOR_REVIEW","submittedDate":"2026-12-04T07:00:00Z"}}}`))
			},
			wantSubmission: "rs-new",
			wantItems: []map[string]any{
				{"type": "appStoreVersions", "id": "version-1", "reviewSubmissionItemId": "item-v", "named": true},
				{"type": "subscriptionGroupVersions", "id": "gv-1", "reviewSubmissionItemId": "item-gv1", "named": true},
				{"type": "subscriptionVersions", "id": "sv-1", "reviewSubmissionItemId": "item-sv1", "named": true},
				{"type": "subscriptionVersions", "id": "sv-2", "reviewSubmissionItemId": "item-sv2", "named": true},
				{"type": "subscriptionGroupVersions", "id": "gv-2", "reviewSubmissionItemId": "item-gv2", "named": true},
				{"type": "subscriptionVersions", "id": "sv-3", "reviewSubmissionItemId": "item-sv3", "named": true},
			},
			wantStderr: []string{
				"Skipped subscription sub-4 in group group-2 (state is MISSING_METADATA",
				"has no approved subscription yet",
			},
			rejectStderr: []string{"Not named:", "are not automatically included"},
		},
		{
			name: "reused draft marks named subscription true and keeps unrequested draft item false",
			args: []string{"--subscription-id", "sub-1", "--confirm"},
			register: func(reg *asctest.Registry) {
				existing := reviewSubmissionItemsCollectionJSON("draft-1",
					reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
					reviewSubmissionItemJSON("item-other", "subscriptionVersion", "subscriptionVersions", "sv-other"),
				)
				registerReviewSubmitPreflight(reg, "")
				registerDraftLookups(reg, "draft-1", existing)
				registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "READY_TO_SUBMIT", "APPROVED", "PREPARE_FOR_SUBMISSION")
				reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"45","processingState":"VALID"}}}`))
				reg.Register(reviewSubmissionItemCreateMatcher("draft-1", "subscriptionVersion", "subscriptionVersions", "sv-1"), reviewSubmissionItemCreatedResponse("item-sv1"))
				registerSubmissionReadAndItems(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1",
					reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
					reviewSubmissionItemJSON("item-other", "subscriptionVersion", "subscriptionVersions", "sv-other"),
					reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
				))
				registerReviewSubmitAttachedBuild(reg)
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/draft-1").JSONBody(`{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"submitted":true}}}`),
					asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"state":"WAITING_FOR_REVIEW","submittedDate":"2026-12-04T07:05:00Z"}}}`))
			},
			wantSubmission: "draft-1",
			wantItems: []map[string]any{
				{"type": "appStoreVersions", "id": "version-1", "reviewSubmissionItemId": "item-v", "named": true},
				{"type": "subscriptionVersions", "id": "sv-other", "reviewSubmissionItemId": "item-other", "named": false},
				{"type": "subscriptionVersions", "id": "sv-1", "reviewSubmissionItemId": "item-sv1", "named": true},
			},
			wantStderr: []string{
				"Review submission draft-1 holds 1 item this command did not name",
				"Not named: subscriptionVersions sv-other (review item item-other).",
			},
			rejectStderr: []string{"Not named: subscriptionVersions sv-1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			tt.register(reg)

			args := append([]string{"review", "submit", "--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--output", "json"}, tt.args...)
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if err != nil {
				t.Fatalf("run error: %v\nstderr=%s", err, stderr)
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			}
			for _, reject := range tt.rejectStderr {
				if strings.Contains(stderr, reject) {
					t.Fatalf("stderr = %q, must not contain %q", stderr, reject)
				}
			}
			var payload struct {
				SubmissionID string           `json:"submissionId"`
				ReviewItems  []map[string]any `json:"reviewItems"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
			}
			if payload.SubmissionID != tt.wantSubmission {
				t.Fatalf("submissionId = %q, want %q", payload.SubmissionID, tt.wantSubmission)
			}
			gotItems, _ := json.Marshal(payload.ReviewItems)
			wantJSON, _ := json.Marshal(tt.wantItems)
			if string(gotItems) != string(wantJSON) {
				t.Fatalf("reviewItems = %s, want %s", gotItems, wantJSON)
			}
		})
	}
}

// TestReviewSubmitWithSubscriptionsDryRun verifies --dry-run lists every item
// that would be staged and submitted (marking named vs unnamed items accurately)
// and executes zero write requests.
func TestReviewSubmitWithSubscriptionsDryRun(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	existing := reviewSubmissionItemsCollectionJSON("draft-1",
		reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
		reviewSubmissionItemJSON("item-other", "subscriptionVersion", "subscriptionVersions", "sv-other"),
	)

	reg := asctest.NewRegistry(t)
	registerReviewSubmitPreflight(reg, "")
	registerDraftLookups(reg, "draft-1", existing)
	registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "READY_TO_SUBMIT", "PREPARE_FOR_SUBMISSION", "PREPARE_FOR_SUBMISSION")
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1", "include=app,preReleaseVersion"), reviewSubmitReplacementBuild("app-1"))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg),
		"review", "submit",
		"--app", "app-1",
		"--version", "1.2.3",
		"--build-id", "build-1",
		"--subscription-id", "sub-1",
		"--dry-run",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("dry-run error: %v\nstderr=%s", err, stderr)
	}
	for _, want := range []string{
		"Would stage and submit subscriptionGroupVersions gv-1 on review submission draft-1.",
		"Would stage and submit subscriptionVersions sv-1 on review submission draft-1.",
		"Not named: subscriptionVersions sv-other (review item item-other).",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "Not named: subscriptionVersions sv-1") || strings.Contains(stderr, "Not named: subscriptionGroupVersions gv-1") {
		t.Fatalf("stderr = %q, named items must not be listed as Not named", stderr)
	}

	var payload struct {
		DryRun      bool             `json:"dryRun"`
		WouldSubmit bool             `json:"wouldSubmit"`
		ReviewItems []map[string]any `json:"reviewItems"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	if !payload.DryRun || !payload.WouldSubmit {
		t.Fatalf("expected dryRun=true wouldSubmit=true, got %+v", payload)
	}
	wantItems := []map[string]any{
		{"type": "appStoreVersions", "id": "version-1", "reviewSubmissionItemId": "item-v", "named": true},
		{"type": "subscriptionGroupVersions", "id": "gv-1", "named": true},
		{"type": "subscriptionVersions", "id": "sv-1", "named": true},
		{"type": "subscriptionVersions", "id": "sv-other", "reviewSubmissionItemId": "item-other", "named": false},
	}
	gotItems, _ := json.Marshal(payload.ReviewItems)
	wantJSON, _ := json.Marshal(wantItems)
	if string(gotItems) != string(wantJSON) {
		t.Fatalf("reviewItems = %s, want %s", gotItems, wantJSON)
	}
}

func registerTwoVersionPages(reg *asctest.Registry, path, resourceType, firstID, firstState, secondID, secondState string) {
	self := "https://api.appstoreconnect.apple.com" + path + "?limit=200"
	next := "https://api.appstoreconnect.apple.com" + path + "?cursor=2&limit=200"
	reg.Register(asctest.GET(path, "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"`+resourceType+`","id":"`+firstID+`","attributes":{"version":2,"state":"`+firstState+`"}}],"links":{"self":"`+self+`","next":"`+next+`"}}`))
	reg.Register(asctest.GET(path, "cursor=2", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"`+resourceType+`","id":"`+secondID+`","attributes":{"version":1,"state":"`+secondState+`"}}],"links":{"self":"`+next+`"}}`))
}

// Catches an approved group, or a subscription version that can be submitted,
// going unseen because it is on a later page of the version history.
func TestReviewSubmitReadsEveryPageOfVersionHistory(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	registerReviewSubmitPreflight(reg, "")
	registerDraftLookups(reg, "", "")
	registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "READY_TO_SUBMIT", "", "")
	registerTwoVersionPages(reg, "/v1/subscriptionGroups/group-1/versions", "subscriptionGroupVersions", "gv-2", "PREPARE_FOR_SUBMISSION", "gv-1", "APPROVED")
	registerTwoVersionPages(reg, "/v1/subscriptions/sub-1/versions", "subscriptionVersions", "sv-1", "REPLACED_WITH_NEW_VERSION", "sv-2", "READY_FOR_REVIEW")
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"45","processingState":"VALID"}}}`))

	_, stderr, err := runRootWithDeps(t, stubClient(t, reg),
		"review", "submit", "--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--subscription-id", "sub-1", "--dry-run", "--output", "json",
	)
	if err != nil {
		t.Fatalf("dry-run error: %v\nstderr=%s", err, stderr)
	}
	if !strings.Contains(stderr, "Would stage and submit subscriptionVersions sv-2 on a new review submission.") || strings.Contains(stderr, "gv-2") {
		t.Fatalf("stderr = %q, want subscription version sv-2 without group version gv-2", stderr)
	}
}

// TestReviewSubmitWithSubscriptionsRollback verifies that staging or submit
// failures roll back ONLY the items added by this run in reverse order, leave
// pre-existing draft items untouched, never cancel a submission, and emit
// rollback notes to stderr.
func TestReviewSubmitWithSubscriptionsRollback(t *testing.T) {
	registerCommon := func(reg *asctest.Registry, draftID, draftItems string) {
		registerReviewSubmitPreflight(reg, "")
		registerDraftLookups(reg, draftID, draftItems)
		registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "READY_TO_SUBMIT", "PREPARE_FOR_SUBMISSION", "PREPARE_FOR_SUBMISSION")
		reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"45","processingState":"VALID"}}}`))
	}

	// registerSubmittedDuringWait stages a new draft whose first submit is
	// refused, then reports that something else submitted it.
	registerSubmittedDuringWait := func(reg *asctest.Registry, versionState string, read asctest.Matcher, answer asctest.Responder) {
		registerCommon(reg, "", "")
		reg.Register(asctest.POST("/v1/reviewSubmissions"), asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
		registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new"))
		reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "appStoreVersion", "appStoreVersions", "version-1"), reviewSubmissionItemCreatedResponse("item-v"))
		reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
		reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionVersion", "subscriptionVersions", "sv-1"), reviewSubmissionItemCreatedResponse("item-sv1"))
		registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new",
			reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
			reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"),
			reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
		))
		registerReviewSubmitAttachedBuild(reg)
		reg.Register(asctest.PATCH("/v1/reviewSubmissions/rs-new"), asctest.JSON(http.StatusConflict, submitVersionStateConflictBody))
		for _, state := range []string{"PREPARE_FOR_SUBMISSION", versionState} {
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"`+state+`"}}}`))
		}
		reg.Register(read, answer)
	}
	submitted := asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"platform":"IOS","state":"WAITING_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`)
	const submittedErr = "review submission rs-new is now in state WAITING_FOR_REVIEW; something else changed it while this command was running, so nothing was undone"
	const submittedHint = "`asc review submissions-get --id \"rs-new\" --include items,appStoreVersionForReview`"

	tests := []struct {
		name        string
		register    func(*asctest.Registry)
		wantErr     []string
		wantHint    string
		wantStderr  []string
		wantDeletes []string
	}{
		{
			name: "submit failure on reused draft deletes only newly staged items in reverse order",
			register: func(reg *asctest.Registry) {
				existing := reviewSubmissionItemsCollectionJSON("draft-1",
					reviewSubmissionItemJSON("item-v-existing", "appStoreVersion", "appStoreVersions", "version-1"),
					reviewSubmissionItemJSON("item-sub-existing", "subscriptionVersion", "subscriptionVersions", "sv-existing"),
				)
				registerCommon(reg, "draft-1", existing)
				reg.Register(reviewSubmissionItemCreateMatcher("draft-1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
				reg.Register(reviewSubmissionItemCreateMatcher("draft-1", "subscriptionVersion", "subscriptionVersions", "sv-1"), reviewSubmissionItemCreatedResponse("item-sv1"))
				registerSubmissionReadAndItems(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1",
					reviewSubmissionItemJSON("item-v-existing", "appStoreVersion", "appStoreVersions", "version-1"),
					reviewSubmissionItemJSON("item-sub-existing", "subscriptionVersion", "subscriptionVersions", "sv-existing"),
					reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"),
					reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
				))
				registerReviewSubmitAttachedBuild(reg)
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/draft-1").JSONBody(`{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"submitted":true}}}`),
					asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Cannot submit","detail":"Missing pricing"}]}`))
				reg.Register(asctest.GET("/v1/reviewSubmissions/draft-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"}}}`))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-sv1"), asctest.JSON(http.StatusNoContent, ""))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-gv1"), asctest.JSON(http.StatusNoContent, ""))
			},
			wantErr: []string{"Missing pricing", "removed review item item-sv1", "removed review item item-gv1"},
			wantStderr: []string{
				"Rollback: removed review item item-sv1 (subscriptionVersions sv-1), which this run added",
				"Rollback: removed review item item-gv1 (subscriptionGroupVersions gv-1), which this run added",
			},
			wantDeletes: []string{
				"DELETE /v1/reviewSubmissionItems/item-sv1",
				"DELETE /v1/reviewSubmissionItems/item-gv1",
			},
		},
		{
			name: "subscription removed during the wait for the version rolls back the rest",
			register: func(reg *asctest.Registry) {
				version := reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1")
				group := reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1")
				registerCommon(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1", version))
				reg.Register(reviewSubmissionItemCreateMatcher("draft-1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
				reg.Register(reviewSubmissionItemCreateMatcher("draft-1", "subscriptionVersion", "subscriptionVersions", "sv-1"), reviewSubmissionItemCreatedResponse("item-sv1"))
				registerSubmissionReadAndItems(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1", version, group, reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1")))
				registerReviewSubmitAttachedBuild(reg)
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/draft-1"), asctest.JSON(http.StatusConflict, submitVersionStateConflictBody))
				for _, state := range []string{"PREPARE_FOR_SUBMISSION", "READY_FOR_REVIEW"} {
					reg.Register(asctest.GET("/v1/appStoreVersions/version-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"`+state+`"}}}`))
				}
				registerSubmissionReadAndItems(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1", version, group))
				reg.Register(asctest.GET("/v1/reviewSubmissions/draft-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"}}}`))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-sv1"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-gv1"), asctest.JSON(http.StatusNoContent, ""))
			},
			wantErr:     []string{"review submission draft-1 no longer holds subscriptionVersions/sv-1; nothing was submitted", "review item item-sv1 (subscriptionVersions sv-1), which this run added, was already removed", "removed review item item-gv1"},
			wantDeletes: []string{"DELETE /v1/reviewSubmissionItems/item-sv1", "DELETE /v1/reviewSubmissionItems/item-gv1"},
		},
		{
			name: "subscription removed before the submit rolls back the rest",
			register: func(reg *asctest.Registry) {
				version := reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1")
				registerCommon(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1", version, reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1")))
				reg.Register(reviewSubmissionItemCreateMatcher("draft-1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
				registerSubmissionReadAndItems(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1", version, reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1")))
				reg.Register(asctest.GET("/v1/reviewSubmissions/draft-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"}}}`))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-gv1"), asctest.JSON(http.StatusNoContent, ""))
			},
			wantErr:     []string{"review submission draft-1 no longer holds subscriptionVersions/sv-1; nothing was submitted", "removed review item item-gv1"},
			wantDeletes: []string{"DELETE /v1/reviewSubmissionItems/item-gv1"},
		},
		{
			name: "subscription removed during the second wait for the build rolls back the rest",
			register: func(reg *asctest.Registry) {
				version := reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1")
				group := reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1")
				subscription := reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1")
				registerCommon(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1", version, subscription))
				reg.Register(reviewSubmissionItemCreateMatcher("draft-1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
				for range 2 {
					registerSubmissionReadAndItems(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1", version, group, subscription))
					reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-0"}}`))
					registerReviewSubmitAttachedBuild(reg)
				}
				registerSubmissionReadAndItems(reg, "draft-1", reviewSubmissionItemsCollectionJSON("draft-1", version, group))
				reg.Register(asctest.GET("/v1/reviewSubmissions/draft-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"}}}`))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-gv1"), asctest.JSON(http.StatusNoContent, ""))
			},
			wantErr:     []string{"review submission draft-1 no longer holds subscriptionVersions/sv-1; nothing was submitted", "removed review item item-gv1"},
			wantDeletes: []string{"DELETE /v1/reviewSubmissionItems/item-gv1"},
		},
		{
			name: "submitted elsewhere during the wait is left alone",
			register: func(reg *asctest.Registry) {
				registerSubmittedDuringWait(reg, "WAITING_FOR_REVIEW", asctest.GET("/v1/reviewSubmissions/rs-new"), submitted)
			},
			wantErr:  []string{submittedErr},
			wantHint: submittedHint,
		},
		{
			name: "a draft whose state cannot be read after the wait is left alone",
			register: func(reg *asctest.Registry) {
				registerSubmittedDuringWait(reg, "WAITING_FOR_REVIEW", asctest.GET("/v1/reviewSubmissions/rs-new"), asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`))
			},
			wantErr:  []string{"is not in valid state", "nothing was undone, because the state of review submission rs-new could not be read"},
			wantHint: submittedHint,
		},
		{
			name: "submitted elsewhere right after the wait is left alone",
			register: func(reg *asctest.Registry) {
				registerSubmittedDuringWait(reg, "READY_FOR_REVIEW", asctest.GET("/v1/reviewSubmissions/rs-new", "include=app"), submitted)
			},
			wantErr:  []string{submittedErr},
			wantHint: submittedHint,
		},
		{
			name: "submit failure on newly created draft deletes version and subscription items in reverse order and keeps the draft",
			register: func(reg *asctest.Registry) {
				registerCommon(reg, "", "")
				reg.Register(asctest.POST("/v1/reviewSubmissions").JSONBody(`{"data":{"type":"reviewSubmissions","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
				registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "appStoreVersion", "appStoreVersions", "version-1"), reviewSubmissionItemCreatedResponse("item-v"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionVersion", "subscriptionVersions", "sv-1"), reviewSubmissionItemCreatedResponse("item-sv1"))
				registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new",
					reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
					reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"),
					reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
				))
				registerReviewSubmitAttachedBuild(reg)
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/rs-new").JSONBody(`{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"submitted":true}}}`),
					asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Cannot submit","detail":"Age rating mismatch"}]}`))
				reg.Register(asctest.GET("/v1/reviewSubmissions/rs-new"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"}}}`))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-sv1"), asctest.JSON(http.StatusNoContent, ""))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-gv1"), asctest.JSON(http.StatusNoContent, ""))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-v"), asctest.JSON(http.StatusNoContent, ""))
			},
			wantErr: []string{"Age rating mismatch", "removed review item item-sv1", "removed review item item-gv1", "removed review item item-v", "kept review submission rs-new"},
			wantStderr: []string{
				"Rollback: removed review item item-sv1 (subscriptionVersions sv-1), which this run added",
				"Rollback: removed review item item-gv1 (subscriptionGroupVersions gv-1), which this run added",
				"Rollback: removed review item item-v (appStoreVersions version-1), which this run added",
				"Rollback: kept review submission rs-new, which this run created",
			},
			wantDeletes: []string{
				"DELETE /v1/reviewSubmissionItems/item-sv1",
				"DELETE /v1/reviewSubmissionItems/item-gv1",
				"DELETE /v1/reviewSubmissionItems/item-v",
			},
		},
		{
			name: "submit failure with an unknown outcome keeps every item and the created draft",
			register: func(reg *asctest.Registry) {
				registerCommon(reg, "", "")
				reg.Register(asctest.POST("/v1/reviewSubmissions").JSONBody(`{"data":{"type":"reviewSubmissions","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
				registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "appStoreVersion", "appStoreVersions", "version-1"), reviewSubmissionItemCreatedResponse("item-v"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionVersion", "subscriptionVersions", "sv-1"), reviewSubmissionItemCreatedResponse("item-sv1"))
				registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new",
					reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
					reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"),
					reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
				))
				registerReviewSubmitAttachedBuild(reg)
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/rs-new").JSONBody(`{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"submitted":true}}}`),
					asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`))
			},
			wantStderr: []string{"Preserved newly created review submission rs-new"},
		},
		{
			name: "staging failure on second subscription item rolls back version and earlier group item",
			register: func(reg *asctest.Registry) {
				registerCommon(reg, "", "")
				reg.Register(asctest.POST("/v1/reviewSubmissions").JSONBody(`{"data":{"type":"reviewSubmissions","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`),
					asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"rs-new","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
				registerSubmissionReadAndItems(reg, "rs-new", reviewSubmissionItemsCollectionJSON("rs-new"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "appStoreVersion", "appStoreVersions", "version-1"), reviewSubmissionItemCreatedResponse("item-v"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"), reviewSubmissionItemCreatedResponse("item-gv1"))
				reg.Register(reviewSubmissionItemCreateMatcher("rs-new", "subscriptionVersion", "subscriptionVersions", "sv-1"),
					asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Invalid subscription item","detail":"subscriptionVersions with id 'sv-1' is not in valid state"}]}`))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-gv1"), asctest.JSON(http.StatusNoContent, ""))
				reg.Register(asctest.DELETE("/v1/reviewSubmissionItems/item-v"), asctest.JSON(http.StatusNoContent, ""))
			},
			wantErr: []string{"subscriptionVersions with id 'sv-1' is not in valid state", "removed review item item-gv1", "removed review item item-v", "kept review submission rs-new, which this run created"},
			wantStderr: []string{
				"Rollback: removed review item item-gv1 (subscriptionGroupVersions gv-1), which this run added",
				"Rollback: removed review item item-v (appStoreVersions version-1), which this run added",
				"Rollback: kept review submission rs-new, which this run created",
			},
			wantDeletes: []string{
				"DELETE /v1/reviewSubmissionItems/item-gv1",
				"DELETE /v1/reviewSubmissionItems/item-v",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			tt.register(reg)

			_, stderr, err := runReviewSubmitWithClock(t, reg, 10*time.Second,
				"--app", "app-1",
				"--version", "1.2.3",
				"--build-id", "build-1",
				"--subscription-id", "sub-1",
				"--confirm",
				"--output", "json",
			)
			if err == nil {
				t.Fatal("expected submit error, got nil")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("err = %q, want %q", err.Error(), want)
				}
			}
			if tt.wantHint != "" && (rootcmd.ExitCodeFromError(err) != rootcmd.ExitConflict || !strings.Contains(errorHint(err), tt.wantHint)) {
				t.Fatalf("err = %v, hint = %q, want a conflict with hint %q", err, errorHint(err), tt.wantHint)
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			}

			var deletes []string
			for _, req := range reg.Requests() {
				if req.Method == http.MethodDelete {
					deletes = append(deletes, req.Method+" "+req.URL.Path)
				}
			}
			gotDeletes, _ := json.Marshal(deletes)
			wantDeletes, _ := json.Marshal(tt.wantDeletes)
			if string(gotDeletes) != string(wantDeletes) {
				t.Fatalf("DELETE sequence = %s, want %s", gotDeletes, wantDeletes)
			}
		})
	}
}

// TestReviewSubmitWithSubscriptionsRerunIdempotent covers rerunning against a
// draft that already holds the version, group version, and subscription version,
// plus reruns against an already-submitted WAITING_FOR_REVIEW submission.
func TestReviewSubmitWithSubscriptionsRerunIdempotent(t *testing.T) {
	registerDraftRerunBase := func(reg *asctest.Registry) {
		existing := reviewSubmissionItemsCollectionJSON("draft-1",
			reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
			reviewSubmissionItemJSON("item-gv1", "subscriptionGroupVersion", "subscriptionGroupVersions", "gv-1"),
			reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
		)
		registerReviewSubmitPreflight(reg, "")
		registerDraftLookups(reg, "draft-1", existing)
		registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "READY_TO_SUBMIT", "PREPARE_FOR_SUBMISSION", "PREPARE_FOR_SUBMISSION")
		reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"45","processingState":"VALID"}}}`))
		registerSubmissionReadAndItems(reg, "draft-1", existing)
	}

	t.Run("succeeds with zero item POSTs and named=true for all items", func(t *testing.T) {
		t.Setenv("ASC_APP_ID", "")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

		reg := asctest.NewRegistry(t)
		registerDraftRerunBase(reg)
		registerReviewSubmitAttachedBuild(reg)
		reg.Register(asctest.PATCH("/v1/reviewSubmissions/draft-1").JSONBody(`{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"submitted":true}}}`),
			asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"state":"WAITING_FOR_REVIEW","submittedDate":"2026-12-04T07:10:00Z"}}}`))

		stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg),
			"review", "submit",
			"--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--subscription-id", "sub-1", "--confirm", "--output", "json",
		)
		if err != nil {
			t.Fatalf("rerun error: %v\nstderr=%s", err, stderr)
		}
		if strings.Contains(stderr, "Not named:") {
			t.Fatalf("stderr = %q, must not emit Not named warnings on explicit rerun", stderr)
		}
		for _, req := range reg.Requests() {
			if req.Method == http.MethodPost {
				t.Fatalf("unexpected POST during idempotent rerun: %s %s", req.Method, req.URL.Path)
			}
		}

		var payload struct {
			SubmissionID string           `json:"submissionId"`
			ReviewItems  []map[string]any `json:"reviewItems"`
		}
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
		}
		wantItems := []map[string]any{
			{"type": "appStoreVersions", "id": "version-1", "reviewSubmissionItemId": "item-v", "named": true},
			{"type": "subscriptionGroupVersions", "id": "gv-1", "reviewSubmissionItemId": "item-gv1", "named": true},
			{"type": "subscriptionVersions", "id": "sv-1", "reviewSubmissionItemId": "item-sv1", "named": true},
		}
		gotItems, _ := json.Marshal(payload.ReviewItems)
		wantJSON, _ := json.Marshal(wantItems)
		if string(gotItems) != string(wantJSON) {
			t.Fatalf("reviewItems = %s, want %s", gotItems, wantJSON)
		}
	})

	t.Run("submit failure on idempotent rerun sends zero DELETE requests", func(t *testing.T) {
		t.Setenv("ASC_APP_ID", "")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

		reg := asctest.NewRegistry(t)
		registerDraftRerunBase(reg)
		registerReviewSubmitAttachedBuild(reg)
		reg.Register(asctest.PATCH("/v1/reviewSubmissions/draft-1").JSONBody(`{"data":{"type":"reviewSubmissions","id":"draft-1","attributes":{"submitted":true}}}`),
			asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Cannot submit","detail":"Missing screenshot"}]}`))

		_, _, err := runRootWithDeps(t, stubClient(t, reg),
			"review", "submit",
			"--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--subscription-id", "sub-1", "--confirm", "--output", "json",
		)
		if err == nil {
			t.Fatal("expected submit failure on rerun, got nil")
		}
		for _, req := range reg.Requests() {
			if req.Method == http.MethodDelete {
				t.Fatalf("unexpected DELETE on pre-existing item during failed rerun: %s", req.URL.Path)
			}
		}
	})

	t.Run("already submitted version checks whether requested subscription is included", func(t *testing.T) {
		openJSON := `{"data":[{"type":"reviewSubmissions","id":"open-1","attributes":{"state":"WAITING_FOR_REVIEW","platform":"IOS"},"relationships":{"appStoreVersionForReview":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`
		registerOpen := func(reg *asctest.Registry, openItems string) {
			registerReviewSubmitPreflight(reg, openJSON)
			reg.Register(asctest.GET("/v1/reviewSubmissions/open-1/items", "include=appStoreVersion", "limit=200"),
				asctest.JSON(http.StatusOK, reviewSubmissionItemsCollectionJSON("open-1", reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"))))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"45","processingState":"VALID"}}}`))
			reg.Register(asctest.GET("/v1/reviewSubmissions/open-1/items", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"),
				asctest.JSON(http.StatusOK, openItems))
			registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "WAITING_FOR_REVIEW", "", "WAITING_FOR_REVIEW")
		}

		t.Run("exits 0 when subscription is already in open submission", func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			registerOpen(reg, reviewSubmissionItemsCollectionJSON("open-1",
				reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
				reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
			))
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
				"review", "submit", "--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--subscription-id", "sub-1", "--confirm", "--output", "json",
			)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit code = %d, want 0; stderr=%s", code, stderr)
			}
			var payload struct {
				SubmissionID     string `json:"submissionId"`
				AlreadySubmitted bool   `json:"alreadySubmitted"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
			}
			if !payload.AlreadySubmitted || payload.SubmissionID != "open-1" {
				t.Fatalf("payload = %+v, want alreadySubmitted=true submissionId=open-1", payload)
			}
		})

		t.Run("exits ExitConflict when open submission does not include subscription", func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			registerOpen(reg, reviewSubmissionItemsCollectionJSON("open-1",
				reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
			))
			_, stderr, code := runWithDeps(t, stubClient(t, reg),
				"review", "submit", "--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--subscription-id", "sub-1", "--confirm",
			)
			if code != rootcmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (ExitConflict); stderr=%s", code, rootcmd.ExitConflict, stderr)
			}
			if !strings.Contains(stderr, "does not include subscription") {
				t.Fatalf("stderr = %q, want missing subscription explanation", stderr)
			}
		})
		t.Run("exits ExitConflict when open submission holds only part of a group", func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			registerReviewSubmitPreflight(reg, openJSON)
			reg.Register(asctest.GET("/v1/reviewSubmissions/open-1/items", "include=appStoreVersion", "limit=200"),
				asctest.JSON(http.StatusOK, reviewSubmissionItemsCollectionJSON("open-1", reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"))))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"45","processingState":"VALID"}}}`))
			reg.Register(asctest.GET("/v1/reviewSubmissions/open-1/items", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"),
				asctest.JSON(http.StatusOK, reviewSubmissionItemsCollectionJSON("open-1",
					reviewSubmissionItemJSON("item-v", "appStoreVersion", "appStoreVersions", "version-1"),
					reviewSubmissionItemJSON("item-sv1", "subscriptionVersion", "subscriptionVersions", "sv-1"),
				)))
			reg.Register(asctest.GET("/v1/apps/app-1/subscriptionGroups", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Starter"}}],"links":{}}`))
			reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/subscriptions", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Monthly","state":"WAITING_FOR_REVIEW"}},{"type":"subscriptions","id":"sub-2","attributes":{"name":"Yearly","state":"READY_TO_SUBMIT"}},{"type":"subscriptions","id":"sub-3","attributes":{"name":"Weekly","state":"APPROVED"}}],"links":{}}`))
			for id, state := range map[string]string{"1": "WAITING_FOR_REVIEW", "3": "APPROVED"} {
				reg.Register(asctest.GET("/v1/subscriptions/sub-"+id+"/versions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionVersions","id":"sv-`+id+`","attributes":{"version":1,"state":"`+state+`"}}],"links":{}}`))
			}
			registerTwoVersionPages(reg, "/v1/subscriptions/sub-2/versions", "subscriptionVersions", "sv-old", "REPLACED_WITH_NEW_VERSION", "sv-2", "PREPARE_FOR_SUBMISSION")
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
				"review", "submit", "--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--subscription-group-id", "group-1", "--confirm",
			)
			if code != rootcmd.ExitConflict || stdout != "" {
				t.Fatalf("exit code = %d, want %d (ExitConflict); stdout=%s stderr=%s", code, rootcmd.ExitConflict, stdout, stderr)
			}
			if want := `holds subscription group "group-1" without subscription "sub-2"; cancel`; !strings.Contains(stderr, want) {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	})
}

// TestReviewSubmitWithSubscriptionsValidationErrors checks pre-HTTP empty flag
// rejection and pre-write API readiness, ambiguity, and conflict diagnostics/exit codes.
func TestReviewSubmitWithSubscriptionsValidationErrors(t *testing.T) {
	t.Run("empty subscription-id is rejected at parse time", func(t *testing.T) {
		t.Setenv("ASC_APP_ID", "")
		assertUsageExitWithDeps(t, nil, []string{
			"review", "submit", "--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--subscription-id", "  ", "--confirm",
		}, "value cannot be empty")
	})

	tests := []struct {
		name           string
		args           []string
		register       func(*asctest.Registry)
		wantErr        string
		rejectErr      string
		wantDiagnostic shared.DiagnosticCode
		wantParam      string
		wantExitCode   int
	}{
		{
			name: "MISSING_METADATA subscription fails before build attach",
			args: []string{"--subscription-id", "sub-2"},
			register: func(reg *asctest.Registry) {
				registerReviewSubmitPreflight(reg, "")
				registerDraftLookups(reg, "", "")
				registerSingleSubscriptionCatalog(reg, "sub-2", "com.example.yearly", "Yearly", "MISSING_METADATA", "PREPARE_FOR_SUBMISSION", "")
			},
			wantErr:        "MISSING_METADATA",
			wantDiagnostic: shared.DiagnosticStateNotReady,
			wantParam:      "--subscription-id",
		},
		{
			name: "unknown subscription selector returns resource_not_found",
			args: []string{"--subscription-id", "missing-sub"},
			register: func(reg *asctest.Registry) {
				registerReviewSubmitPreflight(reg, "")
				registerDraftLookups(reg, "", "")
				registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "READY_TO_SUBMIT", "PREPARE_FOR_SUBMISSION", "")
			},
			wantErr:        "not found",
			wantDiagnostic: shared.DiagnosticResourceNotFound,
			wantParam:      "--subscription-id",
		},
		{
			name: "ambiguous subscription-group-id names --subscription-group-id",
			args: []string{"--subscription-group-id", "Premium"},
			register: func(reg *asctest.Registry) {
				registerReviewSubmitPreflight(reg, "")
				registerDraftLookups(reg, "", "")
				reg.Register(asctest.GET("/v1/apps/app-1/subscriptionGroups", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[`+
						`{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Premium"}},`+
						`{"type":"subscriptionGroups","id":"group-2","attributes":{"referenceName":"premium"}}`+
						`],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/app-1/subscriptionGroups"}}`))
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/subscriptions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Monthly","productId":"com.example.m","state":"READY_TO_SUBMIT"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/subscriptions"}}`))
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-2/subscriptions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-2","attributes":{"name":"Annual","productId":"com.example.y","state":"READY_TO_SUBMIT"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-2/subscriptions"}}`))
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/versions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/versions"}}`))
				reg.Register(asctest.GET("/v1/subscriptionGroups/group-2/versions", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-2/versions"}}`))
			},
			wantErr:        "pass --subscription-group-id with one of",
			rejectErr:      "--group-id",
			wantDiagnostic: shared.DiagnosticInvalidInput,
			wantParam:      "--subscription-group-id",
		},
		{
			name: "subscription already staged on another draft returns ExitConflict and resource_conflict",
			args: []string{"--subscription-id", "sub-1"},
			register: func(reg *asctest.Registry) {
				otherItems := reviewSubmissionItemsCollectionJSON("draft-other",
					reviewSubmissionItemJSON("item-sv-other", "subscriptionVersion", "subscriptionVersions", "sv-1"),
				)
				registerReviewSubmitPreflight(reg, "")
				registerDraftLookups(reg, "draft-other", otherItems)
				registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "READY_TO_SUBMIT", "APPROVED", "PREPARE_FOR_SUBMISSION")
			},
			wantErr:        `asc review items remove --id "item-sv-other" --confirm`,
			wantDiagnostic: shared.DiagnosticResourceConflict,
			wantParam:      "--subscription-id",
			wantExitCode:   rootcmd.ExitConflict,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			tt.register(reg)
			args := append([]string{"review", "submit", "--app", "app-1", "--version", "1.2.3", "--build-id", "build-1", "--confirm"}, tt.args...)
			_, _, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %q, want %q", err.Error(), tt.wantErr)
			}
			if tt.rejectErr != "" && strings.Contains(err.Error(), tt.rejectErr) {
				t.Fatalf("err = %q, must not contain %q", err.Error(), tt.rejectErr)
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok {
				t.Fatalf("expected diagnostic on error, got %v", err)
			}
			if diag.Code != tt.wantDiagnostic || diag.Parameter != tt.wantParam {
				t.Fatalf("diagnostic = %+v, want code=%q param=%q", diag, tt.wantDiagnostic, tt.wantParam)
			}

			if tt.wantExitCode != 0 {
				exitReg := asctest.NewRegistry(t)
				tt.register(exitReg)
				_, stderr, code := runWithDeps(t, stubClient(t, exitReg), args...)
				if code != tt.wantExitCode {
					t.Fatalf("exit code = %d, want %d; stderr=%s", code, tt.wantExitCode, stderr)
				}
			}
		})
	}
}
