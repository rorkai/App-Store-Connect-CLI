package cmdtest

import (
	"net/http"
	"strings"
	"testing"
)

// Synthetic existence 409 for POST /v1/bundleIdCapabilities. It could not be
// recorded: live against app 6759231657's bundle ID on 2026-09-15 and
// 2026-09-25, re-adding an enabled API-creatable capability (IN_APP_PURCHASE)
// returned HTTP 201 with the existing resource instead of a 409. The codes are
// kept defensively and the read-back stays the decisive check.
const capabilityExists409 = `{"errors":[{"id":"3c7e1f92-6b4d-4a58-9c2e-8d1f0a3b5c74","status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"The provided entity includes an attribute with a value that has already been used","detail":"The capability is already enabled for this bundle ID.","source":{"pointer":"/data/attributes/capabilityType"}}]}`

// Apple's 409 for a capability type the API will not create, recorded live
// against app 6759231657's bundle ID (the type was already enabled there
// through the portal). The Expected-one-of list is abbreviated. Not an
// existence conflict, so it must keep failing without a read-back.
const capabilityTypeRejected409 = `{"errors":[{"id":"032ccc48-fe85-44e8-bd80-c41f0ec7ec69","status":"409","code":"ENTITY_ERROR.ATTRIBUTE.TYPE","title":"An attribute in the provided entity has the wrong type","detail":"'PRIVATE_CLOUD_COMPUTE' is not a valid value for the attribute 'capabilityType'. Expected one of: 'ICLOUD', 'IN_APP_PURCHASE', 'GAME_CENTER', 'PUSH_NOTIFICATIONS'"}]}`

// Apple's 201 when an enabled API-creatable capability is added again,
// recorded live against app 6759231657's bundle ID (links trimmed): Apple is
// already idempotent here and answers with the existing resource.
// bundleResource answers GET /v1/bundleIds/bundle-1, the lookup capabilities
// add makes to resolve --bundle before creating.
const bundleResource = `{"data":{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app","platform":"IOS"}}}`

const capabilityDuplicateCreated201 = `{"data":{"type":"bundleIdCapabilities","id":"bundle-1_IN_APP_PURCHASE","attributes":{"capabilityType":"IN_APP_PURCHASE"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"bundle-1"}}}}}`

const existingCapabilities = `{"data":[{"type":"bundleIdCapabilities","id":"cap-icloud","attributes":{"capabilityType":"ICLOUD","settings":[]}},{"type":"bundleIdCapabilities","id":"cap-push","attributes":{"capabilityType":"PUSH_NOTIFICATIONS"}}],"links":{}}`

const noCapabilities = `{"data":[],"links":{}}`

// Synthetic existence 409 for POST /v1/reviewSubmissionItems. It could not be
// recorded: the only review submissions a live run may create cannot be
// canceled while READY_FOR_REVIEW, and the disposable app has no reviewable
// item to attach. The codes are kept defensively and the read-back stays the
// decisive check.
const reviewItemExists409 = `{"errors":[{"id":"9e4b2a17-3d8c-4f61-a5b0-7c2e1d9f8a43","status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"The appStoreVersion is already included in a review submission.","source":{"pointer":"/data/relationships/appStoreVersion"}}]}`

// Apple's 409 when the linked version cannot be reviewed, recorded live
// against app 6759231657 on 2026-09-25 (associated errors omitted). Not an
// existence conflict, so it must keep failing without a read-back.
const reviewItemState409 = `{"errors":[{"status":"409","code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"appStoreVersions with id 'version-1' is not in valid state.","detail":"This resource cannot be reviewed, please check associated errors to see why."}]}`

const existingReviewItems = `{"data":[{"type":"reviewSubmissionItems","id":"item-1","attributes":{"state":"READY_FOR_REVIEW"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions/submission-1/items"}}`

// The requested version is on the submission, but as a REMOVED (detached)
// historical item, which is not proof the item is present.
const reviewItemsRemovedVersion = `{"data":[{"type":"reviewSubmissionItems","id":"item-removed","attributes":{"state":"REMOVED"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions/submission-1/items"}}`

// An item list whose inAppPurchaseVersion relationship is present but null,
// the shape Apple uses for a type the item does not carry.
const reviewItemsOtherVersion = `{"data":[{"type":"reviewSubmissionItems","id":"item-9","attributes":{"state":"READY_FOR_REVIEW"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-other"}},"inAppPurchaseVersion":{"data":null}}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions/submission-1/items"}}`

// Live, Apple answers a duplicate add of an API-creatable capability with 201,
// so --if-exists never engages: Apple's envelope is printed as-is, with no
// read-back and no diagnostic.
func TestCapabilitiesAddIfExistsSkipPassesThroughAppleIdempotentCreate(t *testing.T) {
	stdout, stderr, seen, runErr := runIfExistsCommand(t, []string{
		"bundle-ids", "capabilities", "add", "--bundle", "bundle-1",
		"--capability", "IN_APP_PURCHASE", "--if-exists", "skip", "--output", "json",
	}, func(req ifExistsRequest) (*http.Response, error) {
		if req.Method == http.MethodGet && req.Path == "/v1/bundleIds/bundle-1" {
			return jsonResponse(http.StatusOK, bundleResource)
		}
		if req.Method == http.MethodPost && req.Path == "/v1/bundleIdCapabilities" {
			return jsonResponse(http.StatusCreated, capabilityDuplicateCreated201)
		}
		t.Fatalf("unexpected request %s %s", req.Method, req.Path)
		return nil, nil
	})
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if len(seen) != 2 {
		t.Fatalf("requests = %+v, want the bundle lookup and the POST", seen)
	}
	if !strings.Contains(stdout, `"id":"bundle-1_IN_APP_PURCHASE"`) {
		t.Fatalf("stdout = %q, want Apple's 201 envelope", stdout)
	}
	if strings.Contains(stderr, "--if-exists") {
		t.Fatalf("stderr = %q, want no --if-exists diagnostic", stderr)
	}
}

func TestCapabilitiesAddIfExistsSkipReturnsExistingCapability(t *testing.T) {
	stdout, stderr, seen, runErr := runIfExistsCommand(t, []string{
		"bundle-ids", "capabilities", "add", "--bundle", "bundle-1",
		"--capability", "ICLOUD", "--if-exists", "skip", "--output", "json",
	}, func(req ifExistsRequest) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.Path == "/v1/bundleIds/bundle-1":
			return jsonResponse(http.StatusOK, bundleResource)
		case req.Method == http.MethodPost && req.Path == "/v1/bundleIdCapabilities":
			return jsonResponse(http.StatusConflict, capabilityExists409)
		case req.Method == http.MethodGet && req.Path == "/v1/bundleIds/bundle-1/bundleIdCapabilities":
			return jsonResponse(http.StatusOK, existingCapabilities)
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.Path)
			return nil, nil
		}
	})
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if len(seen) != 3 {
		t.Fatalf("requests = %+v, want the bundle lookup, POST, then the read-back GET", seen)
	}
	if !strings.Contains(stdout, `"id":"cap-icloud"`) || !strings.Contains(stdout, "ICLOUD") {
		t.Fatalf("stdout = %q, want the existing ICLOUD capability", stdout)
	}
	if strings.Contains(stdout, "cap-push") {
		t.Fatalf("stdout = %q, must report only the matching capability", stdout)
	}
	if !strings.Contains(stderr, "already enabled") || !strings.Contains(stderr, "cap-icloud") || !strings.Contains(stderr, "--if-exists skip") || strings.Contains(stderr, "profiles") {
		t.Fatalf("stderr = %q, want the already-exists diagnostic", stderr)
	}
}

func TestCapabilitiesAddIfExistsUpdatePatchesSettings(t *testing.T) {
	stdout, stderr, seen, runErr := runIfExistsCommand(t, []string{
		"bundle-ids", "capabilities", "add", "--bundle", "bundle-1",
		"--capability", "ICLOUD",
		"--settings", `[{"key":"ICLOUD_VERSION","options":[{"key":"XCODE_6","enabled":true}]}]`,
		"--if-exists", "update", "--output", "json",
	}, func(req ifExistsRequest) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.Path == "/v1/bundleIds/bundle-1":
			return jsonResponse(http.StatusOK, bundleResource)
		case req.Method == http.MethodPost && req.Path == "/v1/bundleIdCapabilities":
			return jsonResponse(http.StatusConflict, capabilityExists409)
		case req.Method == http.MethodGet && req.Path == "/v1/bundleIds/bundle-1/bundleIdCapabilities":
			return jsonResponse(http.StatusOK, existingCapabilities)
		case req.Method == http.MethodPatch && req.Path == "/v1/bundleIdCapabilities/cap-icloud":
			if !strings.Contains(req.Body, "ICLOUD_VERSION") || !strings.Contains(req.Body, "XCODE_6") {
				t.Fatalf("PATCH body = %s, want the supplied settings", req.Body)
			}
			if strings.Contains(req.Body, "capabilityType") {
				t.Fatalf("PATCH body = %s, must not resend the create-only capabilityType", req.Body)
			}
			return jsonResponse(http.StatusOK, `{"data":{"type":"bundleIdCapabilities","id":"cap-icloud","attributes":{"capabilityType":"ICLOUD","settings":[{"key":"ICLOUD_VERSION","options":[{"key":"XCODE_6","enabled":true}]}]}}}`)
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.Path)
			return nil, nil
		}
	})
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if len(seen) != 4 {
		t.Fatalf("requests = %+v, want the bundle lookup, POST, read-back, PATCH", seen)
	}
	if !strings.Contains(stdout, "XCODE_6") {
		t.Fatalf("stdout = %q, want the PATCH response", stdout)
	}
	if !strings.Contains(stderr, "updated it in place") {
		t.Fatalf("stderr = %q, want the update outcome", stderr)
	}
}

// With no --settings there is nothing the PATCH can carry, so update resolves
// like skip instead of sending an empty PATCH.
func TestCapabilitiesAddIfExistsUpdateWithoutSettingsDoesNotPatch(t *testing.T) {
	_, stderr, seen, runErr := runIfExistsCommand(t, []string{
		"bundle-ids", "capabilities", "add", "--bundle", "bundle-1",
		"--capability", "ICLOUD", "--if-exists", "update", "--output", "json",
	}, func(req ifExistsRequest) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.Path == "/v1/bundleIds/bundle-1":
			return jsonResponse(http.StatusOK, bundleResource)
		case req.Method == http.MethodPost && req.Path == "/v1/bundleIdCapabilities":
			return jsonResponse(http.StatusConflict, capabilityExists409)
		case req.Method == http.MethodGet && req.Path == "/v1/bundleIds/bundle-1/bundleIdCapabilities":
			return jsonResponse(http.StatusOK, existingCapabilities)
		default:
			t.Fatalf("unexpected request %s %s; an empty PATCH must not be sent", req.Method, req.Path)
			return nil, nil
		}
	})
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if len(seen) != 3 {
		t.Fatalf("requests = %+v, want the bundle lookup, POST, then the read-back GET only", seen)
	}
	if !strings.Contains(stderr, "left unchanged") {
		t.Fatalf("stderr = %q, want the left-unchanged outcome", stderr)
	}
}

func TestReviewItemsAddIfExistsSkipReturnsExistingItem(t *testing.T) {
	stdout, stderr, seen, runErr := runIfExistsCommandWithDeps(t, []string{
		"review", "items-add", "--submission", "submission-1",
		"--item-type", "appStoreVersions", "--item-id", "version-1",
		"--if-exists", "skip", "--output", "json",
	}, func(req ifExistsRequest) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v1/reviewSubmissionItems":
			return jsonResponse(http.StatusConflict, reviewItemExists409)
		case req.Method == http.MethodGet && req.Path == "/v1/reviewSubmissions/submission-1/items" && strings.Contains(req.Query, "cursor=unused"):
			return jsonResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Unused page no longer available"}]}`)
		case req.Method == http.MethodGet && req.Path == "/v1/reviewSubmissions/submission-1/items":
			// include= is what materializes the relationship; fields= alone
			// returns items with links only.
			if !strings.Contains(req.Query, "include=appStoreVersion") {
				t.Fatalf("read-back query = %q, want include=appStoreVersion", req.Query)
			}
			return jsonResponse(http.StatusOK, strings.Replace(existingReviewItems, `"links":{"self"`, `"links":{"next":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions/submission-1/items?cursor=unused","self"`, 1))
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.Path)
			return nil, nil
		}
	})
	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if len(seen) != 2 {
		t.Fatalf("requests = %+v, want POST then the read-back GET", seen)
	}
	if !strings.Contains(stdout, `"id":"item-1"`) {
		t.Fatalf("stdout = %q, want the existing item", stdout)
	}
	if !strings.Contains(stderr, "already on submission submission-1") || !strings.Contains(stderr, "item-1") {
		t.Fatalf("stderr = %q, want the already-exists diagnostic", stderr)
	}
}

func TestReviewItemsAddIfExistsSkipRecoversAppleAlreadyAddedConflict(t *testing.T) {
	stdout, stderr, seen, runErr := runIfExistsCommandWithDeps(t, []string{
		"review", "items", "add", "--submission", "submission-1",
		"--item-type", "subscriptionVersions", "--item-id", "version-1",
		"--if-exists", "skip", "--output", "json",
	}, func(req ifExistsRequest) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.Path == "/v1/reviewSubmissionItems":
			return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID.NOT_ALLOWED","title":"subscriptionVersion with id version-1 was already added to this reviewSubmission.","source":{"pointer":"/data/relationships/subscriptionVersion"}}]}`)
		case req.Method == http.MethodGet && req.Path == "/v1/reviewSubmissions/submission-1/items":
			if !strings.Contains(req.Query, "include=subscriptionVersion") {
				t.Fatalf("read-back query = %q, want include=subscriptionVersion", req.Query)
			}
			return jsonResponse(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"item-1","attributes":{"state":"READY_FOR_REVIEW"},"relationships":{"subscriptionVersion":{"data":{"type":"subscriptionVersions","id":"version-1"}}}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions/submission-1/items"}}`)
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.Path)
			return nil, nil
		}
	})
	if runErr != nil || len(seen) != 2 || !strings.Contains(stdout, `"id":"item-1"`) || !strings.Contains(stderr, "left unchanged") {
		t.Fatalf("requests=%+v stdout=%q stderr=%q error=%v, want the existing item after one read-back", seen, stdout, stderr, runErr)
	}
}
