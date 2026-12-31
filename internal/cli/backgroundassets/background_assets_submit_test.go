package backgroundassets

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type fakeSubmitClient struct {
	assets             []ascBackgroundAssetItem
	versions           map[string][]ascBackgroundAssetVersionItem
	assetErr           error
	verErrs            map[string]error
	existingItems      map[string][]asc.ReviewSubmissionItemResource
	createSubmissionID string
	createErr          error
	createItemErrFor   map[string]error
	canceled           []string
	cancelContextErr   error
	cancelErr          error
	submitted          []string
	attached           []string
}

func (f *fakeSubmitClient) GetBackgroundAssets(_ context.Context, _ string, _ ...asc.BackgroundAssetsOption) (*asc.BackgroundAssetsResponse, error) {
	if f.assetErr != nil {
		return nil, f.assetErr
	}
	return &asc.BackgroundAssetsResponse{Data: f.assets}, nil
}

func (f *fakeSubmitClient) GetBackgroundAssetVersions(_ context.Context, backgroundAssetID string, _ ...asc.BackgroundAssetVersionsOption) (*asc.BackgroundAssetVersionsResponse, error) {
	if err, ok := f.verErrs[backgroundAssetID]; ok {
		return nil, err
	}
	return &asc.BackgroundAssetVersionsResponse{Data: f.versions[backgroundAssetID]}, nil
}

func (f *fakeSubmitClient) GetReviewSubmissionStrict(_ context.Context, submissionID string, _ ...asc.ReviewSubmissionOption) (*asc.ReviewSubmissionResponse, error) {
	return &asc.ReviewSubmissionResponse{Data: asc.ReviewSubmissionResource{
		Type:       asc.ResourceTypeReviewSubmissions,
		ID:         submissionID,
		Attributes: asc.ReviewSubmissionAttributes{SubmissionState: asc.ReviewSubmissionStateReadyForReview, Platform: asc.PlatformIOS},
		Relationships: &asc.ReviewSubmissionRelationships{App: &asc.Relationship{Data: asc.ResourceData{
			Type: asc.ResourceTypeApps,
			ID:   "APP",
		}}},
	}}, nil
}

func (f *fakeSubmitClient) GetReviewSubmissionItemsStrict(_ context.Context, submissionID string, _ ...asc.ReviewSubmissionItemsOption) (*asc.ReviewSubmissionItemsResponse, error) {
	return &asc.ReviewSubmissionItemsResponse{Data: f.existingItems[submissionID]}, nil
}

func (f *fakeSubmitClient) CreateReviewSubmission(_ context.Context, _ string, platform asc.Platform) (*asc.ReviewSubmissionResponse, error) {
	if f.createErr != nil {
		return nil, f.createErr
	}
	id := f.createSubmissionID
	if id == "" {
		id = "new-submission"
	}
	return &asc.ReviewSubmissionResponse{Data: asc.ReviewSubmissionResource{
		Type:       asc.ResourceTypeReviewSubmissions,
		ID:         id,
		Attributes: asc.ReviewSubmissionAttributes{Platform: platform, SubmissionState: asc.ReviewSubmissionStateReadyForReview},
	}}, nil
}

func (f *fakeSubmitClient) CreateReviewSubmissionItem(_ context.Context, submissionID string, _ asc.ReviewSubmissionItemType, itemID string) (*asc.ReviewSubmissionItemResponse, error) {
	if err, ok := f.createItemErrFor[itemID]; ok {
		return nil, err
	}
	f.attached = append(f.attached, submissionID+"|"+itemID)
	return &asc.ReviewSubmissionItemResponse{Data: asc.ReviewSubmissionItemResource{ID: submissionID + "|" + itemID}}, nil
}

func (f *fakeSubmitClient) SubmitReviewSubmission(_ context.Context, submissionID string) (*asc.ReviewSubmissionResponse, error) {
	f.submitted = append(f.submitted, submissionID)
	return &asc.ReviewSubmissionResponse{Data: asc.ReviewSubmissionResource{ID: submissionID, Attributes: asc.ReviewSubmissionAttributes{SubmissionState: asc.ReviewSubmissionStateWaitingForReview, SubmittedDate: "2026-05-14T13:00:00Z"}}}, nil
}

func (f *fakeSubmitClient) CancelReviewSubmission(ctx context.Context, submissionID string) (*asc.ReviewSubmissionResponse, error) {
	f.cancelContextErr = ctx.Err()
	f.canceled = append(f.canceled, submissionID)
	if f.cancelErr != nil {
		return nil, f.cancelErr
	}
	return &asc.ReviewSubmissionResponse{Data: asc.ReviewSubmissionResource{ID: submissionID}}, nil
}

func newFakeSubmitClient() *fakeSubmitClient {
	return &fakeSubmitClient{
		assets: []ascBackgroundAssetItem{
			{
				Type:       asc.ResourceTypeBackgroundAssets,
				ID:         "asset-1",
				Attributes: asc.BackgroundAssetAttributes{AssetPackIdentifier: "stamps.us"},
			},
			{
				Type:       asc.ResourceTypeBackgroundAssets,
				ID:         "asset-2",
				Attributes: asc.BackgroundAssetAttributes{AssetPackIdentifier: "stamps.de"},
			},
			{
				Type:       asc.ResourceTypeBackgroundAssets,
				ID:         "asset-archived",
				Attributes: asc.BackgroundAssetAttributes{AssetPackIdentifier: "stamps.archived", Archived: true},
			},
		},
		versions: map[string][]ascBackgroundAssetVersionItem{
			"asset-1": {
				{
					Type:       asc.ResourceTypeBackgroundAssetVersions,
					ID:         "ver-us-1",
					Attributes: asc.BackgroundAssetVersionAttributes{State: "COMPLETE", Version: "1", CreatedDate: "2026-01-01T00:00:00Z"},
				},
				{
					Type:       asc.ResourceTypeBackgroundAssetVersions,
					ID:         "ver-us-2",
					Attributes: asc.BackgroundAssetVersionAttributes{State: "COMPLETE", Version: "2", CreatedDate: "2026-02-01T00:00:00Z"},
				},
				{
					Type:       asc.ResourceTypeBackgroundAssetVersions,
					ID:         "ver-us-3-pending",
					Attributes: asc.BackgroundAssetVersionAttributes{State: "AWAITING_UPLOAD", Version: "3", CreatedDate: "2026-03-01T00:00:00Z"},
				},
			},
			"asset-2": {
				{
					Type:       asc.ResourceTypeBackgroundAssetVersions,
					ID:         "ver-de-1",
					Attributes: asc.BackgroundAssetVersionAttributes{State: "COMPLETE", Version: "1", CreatedDate: "2026-01-15T00:00:00Z"},
				},
			},
		},
	}
}

func TestRollbackBackgroundAssetReviewSubmissionUsesFreshContext(t *testing.T) {
	client := newFakeSubmitClient()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := rollbackBackgroundAssetReviewSubmission(ctx, newBackgroundAssetsTestDeps(nil), client, "sub-1", "validate before adding items", errors.New("invalid receipt"))
	if err == nil || !strings.Contains(err.Error(), "rolled back the submission") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if len(client.canceled) != 1 || client.canceled[0] != "sub-1" {
		t.Fatalf("canceled submissions = %v, want [sub-1]", client.canceled)
	}
	if client.cancelContextErr != nil {
		t.Fatalf("rollback used canceled context: %v", client.cancelContextErr)
	}
}

func TestBackgroundAssetSubmitRequestContextRespectsCallerDeadline(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "2h")
	t.Setenv("ASC_TIMEOUT_SECONDS", "")

	parent, cancelParent := context.WithTimeout(context.Background(), time.Hour)
	defer cancelParent()
	parentDeadline, ok := parent.Deadline()
	if !ok {
		t.Fatal("caller context should have a deadline")
	}

	requestCtx, cancelRequest := backgroundAssetSubmitRequestContext(parent, newBackgroundAssetsTestDeps(nil))
	defer cancelRequest()
	requestDeadline, ok := requestCtx.Deadline()
	if !ok {
		t.Fatal("request context should have a deadline")
	}
	if requestDeadline.After(parentDeadline) {
		t.Fatalf("request deadline %v exceeds caller deadline %v", requestDeadline, parentDeadline)
	}
}

func TestRollbackBackgroundAssetReviewSubmissionRetainsBothFailures(t *testing.T) {
	client := newFakeSubmitClient()
	cause := errors.New("invalid create response")
	cancelErr := errors.New("cancel unavailable")
	client.cancelErr = cancelErr

	err := rollbackBackgroundAssetReviewSubmission(context.Background(), newBackgroundAssetsTestDeps(nil), client, "sub-1", "create review submission", cause)
	if err == nil || !strings.Contains(err.Error(), "rollback also failed") || !strings.Contains(err.Error(), "sub-1") {
		t.Fatalf("rollback error = %v, want leaked submission detail", err)
	}
	if !errors.Is(err, cause) || !errors.Is(err, cancelErr) {
		t.Fatalf("rollback error = %v, want both original and cancellation causes", err)
	}
}

func TestRollbackBackgroundAssetReviewSubmissionKeepsDraftWhenCancelIsRefused(t *testing.T) {
	client := newFakeSubmitClient()
	cause := errors.New("invalid create response")
	// App Store Connect refuses to cancel an unsubmitted draft (READY_FOR_REVIEW).
	cancelErr := errors.New("Resource state is invalid.: Resource is not in cancellable state")
	client.cancelErr = cancelErr

	err := rollbackBackgroundAssetReviewSubmission(context.Background(), newBackgroundAssetsTestDeps(nil), client, "sub-1", "create review submission", cause)
	if err == nil || !strings.Contains(err.Error(), `submission "sub-1" failed; App Store Connect refused to cancel it, so it was kept`) {
		t.Fatalf("rollback error = %v, want kept submission detail", err)
	}
	if strings.Contains(err.Error(), "leaked") {
		t.Fatalf("rollback error = %v, want a refused draft cancel not reported as leaked", err)
	}
	if !errors.Is(err, cause) || !errors.Is(err, cancelErr) {
		t.Fatalf("rollback error = %v, want both original and cancellation causes", err)
	}
	hinted, ok := errors.AsType[*shared.HintedError](err)
	if !ok {
		t.Fatalf("rollback error = %T, want a hinted error", err)
	}
	for _, want := range []string{
		"asc review submissions-get --id sub-1 --include items",
		"--review-submission-id sub-1",
		"asc review submissions-submit --id sub-1 --confirm",
	} {
		if !strings.Contains(hinted.Hint, want) {
			t.Fatalf("hint = %q, want it to contain %q", hinted.Hint, want)
		}
	}
}

func TestResolveBackgroundAssetSubmitItems_All(t *testing.T) {
	client := newFakeSubmitClient()
	items, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: client}, backgroundAssetSubmitSelection{appID: "APP", all: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 non-archived items, got %d (%v)", len(items), items)
	}
	for _, item := range items {
		switch item.BackgroundAssetID {
		case "asset-1":
			if item.BackgroundAssetVersionID != "ver-us-2" {
				t.Errorf("asset-1 should resolve to newest COMPLETE version ver-us-2, got %q", item.BackgroundAssetVersionID)
			}
		case "asset-2":
			if item.BackgroundAssetVersionID != "ver-de-1" {
				t.Errorf("asset-2 should resolve to ver-de-1, got %q", item.BackgroundAssetVersionID)
			}
		default:
			t.Errorf("unexpected asset id %q in result", item.BackgroundAssetID)
		}
	}
}

func TestResolveBackgroundAssetSubmitItems_ExplicitVersionIDs(t *testing.T) {
	client := newFakeSubmitClient()
	items, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: client}, backgroundAssetSubmitSelection{
		appID:              "APP",
		explicitVersionIDs: []string{"vid-1", " vid-2 ", "", "vid-1"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 items after trimming blanks and duplicates, got %d", len(items))
	}
	if items[0].BackgroundAssetVersionID != "vid-1" || items[1].BackgroundAssetVersionID != "vid-2" {
		t.Errorf("unexpected resolved version IDs: %+v", items)
	}
}

func TestResolveBackgroundAssetSubmitItems_AssetPackIdentifierExactMatch(t *testing.T) {
	// The list response also holds packs that were not named.
	items, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: newFakeSubmitClient()}, backgroundAssetSubmitSelection{
		appID:                "APP",
		assetPackIdentifiers: []string{"stamps.us"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 || items[0].BackgroundAssetID != "asset-1" {
		t.Fatalf("expected only asset-1 for stamps.us, got %+v", items)
	}
}

func TestResolveBackgroundAssetSubmitItems_AssetPackIdentifierMissing(t *testing.T) {
	client := newFakeSubmitClient()
	_, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: client}, backgroundAssetSubmitSelection{
		appID:                "APP",
		assetPackIdentifiers: []string{"stamps.us", "stamps.fr"},
	})
	if err == nil || !strings.Contains(err.Error(), "stamps.fr") {
		t.Fatalf("expected error mentioning missing pack stamps.fr, got %v", err)
	}
}

func TestResolveBackgroundAssetSubmitItems_NoCompleteVersion(t *testing.T) {
	client := newFakeSubmitClient()
	client.versions["asset-2"] = []ascBackgroundAssetVersionItem{
		{
			Type:       asc.ResourceTypeBackgroundAssetVersions,
			ID:         "ver-pending",
			Attributes: asc.BackgroundAssetVersionAttributes{State: "AWAITING_UPLOAD", Version: "1"},
		},
	}
	_, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: client}, backgroundAssetSubmitSelection{
		appID:                "APP",
		assetPackIdentifiers: []string{"stamps.de"},
	})
	if err == nil || !strings.Contains(err.Error(), "no version in state COMPLETE") {
		t.Fatalf("expected error about missing COMPLETE version, got %v", err)
	}
}

func TestResolveBackgroundAssetSubmitItems_FilterByID(t *testing.T) {
	client := newFakeSubmitClient()
	items, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: client}, backgroundAssetSubmitSelection{
		appID:              "APP",
		backgroundAssetIDs: []string{"asset-2"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 || items[0].BackgroundAssetID != "asset-2" {
		t.Fatalf("expected only asset-2, got %+v", items)
	}
}

func TestResolveBackgroundAssetSubmitItems_PlatformFilter(t *testing.T) {
	client := newFakeSubmitClient()
	client.versions["asset-1"] = []ascBackgroundAssetVersionItem{
		{
			Type:       asc.ResourceTypeBackgroundAssetVersions,
			ID:         "ver-us-mac",
			Attributes: asc.BackgroundAssetVersionAttributes{State: "COMPLETE", Version: "5", CreatedDate: "2026-04-01T00:00:00Z", Platforms: []asc.Platform{asc.PlatformMacOS}},
		},
		{
			Type:       asc.ResourceTypeBackgroundAssetVersions,
			ID:         "ver-us-ios",
			Attributes: asc.BackgroundAssetVersionAttributes{State: "COMPLETE", Version: "2", CreatedDate: "2026-02-01T00:00:00Z", Platforms: []asc.Platform{asc.PlatformIOS}},
		},
	}
	items, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: client}, backgroundAssetSubmitSelection{
		appID:              "APP",
		platform:           "IOS",
		backgroundAssetIDs: []string{"asset-1"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 1 || items[0].BackgroundAssetVersionID != "ver-us-ios" {
		t.Fatalf("expected IOS version ver-us-ios, got %+v", items)
	}
}

func TestResolveBackgroundAssetSubmitItemsComparesCreationInstants(t *testing.T) {
	client := newFakeSubmitClient()
	client.versions["asset-1"] = []ascBackgroundAssetVersionItem{
		{ID: "older", Attributes: asc.BackgroundAssetVersionAttributes{State: "COMPLETE", Version: "1", CreatedDate: "2026-11-01T01:55:00-07:00"}},
		{ID: "newer", Attributes: asc.BackgroundAssetVersionAttributes{State: "COMPLETE", Version: "2", CreatedDate: "2026-11-01T01:05:00-08:00"}},
	}
	items, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: client}, backgroundAssetSubmitSelection{
		appID:              "APP",
		backgroundAssetIDs: []string{"asset-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].BackgroundAssetVersionID != "newer" {
		t.Fatalf("items = %+v, want the version created last", items)
	}
}

func TestFetchBackgroundAssetDraftItems(t *testing.T) {
	client := newFakeSubmitClient()
	client.existingItems = map[string][]asc.ReviewSubmissionItemResource{
		"sub-1": {
			{
				ID: "item-a",
				Relationships: &asc.ReviewSubmissionItemRelationships{
					BackgroundAssetVersion: &asc.Relationship{Data: asc.ResourceData{Type: asc.ResourceTypeBackgroundAssetVersions, ID: "ver-a"}},
				},
			},
			{
				ID: "item-b",
				Relationships: &asc.ReviewSubmissionItemRelationships{
					BackgroundAssetVersion: &asc.Relationship{Data: asc.ResourceData{Type: asc.ResourceTypeBackgroundAssetVersions, ID: "ver-b"}},
				},
			},
			{
				ID:         "item-removed",
				Attributes: asc.ReviewSubmissionItemAttributes{State: "REMOVED"},
				Relationships: &asc.ReviewSubmissionItemRelationships{
					BackgroundAssetVersion: &asc.Relationship{Data: asc.ResourceData{Type: asc.ResourceTypeBackgroundAssetVersions, ID: "ver-removed"}},
				},
			},
			{
				ID: "item-app-version",
				Relationships: &asc.ReviewSubmissionItemRelationships{
					AppStoreVersion: &asc.Relationship{Data: asc.ResourceData{Type: asc.ResourceTypeAppStoreVersions, ID: "asv-1"}},
				},
			},
		},
	}
	items, err := fetchBackgroundAssetDraftItems(context.Background(), newBackgroundAssetsTestDeps(nil), client, "sub-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []backgroundAssetsSubmitDraftItem{{"item-a", "ver-a"}, {"item-b", "ver-b"}, {"item-app-version", ""}}
	if !slices.Equal(items, want) {
		t.Fatalf("items = %v, want %v", items, want)
	}
}

func TestResolveBackgroundAssetSubmitItems_PlatformMismatchProducesError(t *testing.T) {
	client := newFakeSubmitClient()
	client.versions["asset-1"] = []ascBackgroundAssetVersionItem{
		{
			Type:       asc.ResourceTypeBackgroundAssetVersions,
			ID:         "ver-mac-only",
			Attributes: asc.BackgroundAssetVersionAttributes{State: "COMPLETE", Version: "1", Platforms: []asc.Platform{asc.PlatformMacOS}},
		},
	}
	_, err := resolveBackgroundAssetSubmitItems(context.Background(), backgroundAssetSubmitResolver{d: newBackgroundAssetsTestDeps(nil), client: client}, backgroundAssetSubmitSelection{
		appID:              "APP",
		platform:           "IOS",
		backgroundAssetIDs: []string{"asset-1"},
	})
	if err == nil || !strings.Contains(err.Error(), "for platform IOS") {
		t.Fatalf("expected error for platform mismatch, got %v", err)
	}
}
