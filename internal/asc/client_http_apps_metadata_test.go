package asc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSetAppPromotedPurchases_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, "")
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/apps/app-1/relationships/promotedPurchases" {
			t.Fatalf("expected path /v1/apps/app-1/relationships/promotedPurchases, got %s", req.URL.Path)
		}
		var payload RelationshipRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if len(payload.Data) != 2 {
			t.Fatalf("expected 2 relationships, got %d", len(payload.Data))
		}
		if payload.Data[0].Type != ResourceTypePromotedPurchases {
			t.Fatalf("expected type promotedPurchases, got %q", payload.Data[0].Type)
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.SetAppPromotedPurchases(context.Background(), "app-1", []string{"promo-1", "promo-2"}); err != nil {
		t.Fatalf("SetAppPromotedPurchases() error: %v", err)
	}
}

func TestSetAppPromotedPurchases_EmptyListClears(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, "")
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/apps/app-1/relationships/promotedPurchases" {
			t.Fatalf("expected path /v1/apps/app-1/relationships/promotedPurchases, got %s", req.URL.Path)
		}
		var payload RelationshipRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data == nil {
			t.Fatalf("expected data to be an empty array, got nil")
		}
		if len(payload.Data) != 0 {
			t.Fatalf("expected 0 relationships, got %d", len(payload.Data))
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.SetAppPromotedPurchases(context.Background(), "app-1", nil); err != nil {
		t.Fatalf("SetAppPromotedPurchases() error: %v", err)
	}
}

func TestUpdateAppTag_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appTags","id":"tag-1","attributes":{"name":"Games","visibleInAppStore":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appTags/tag-1" {
			t.Fatalf("expected path /v1/appTags/tag-1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload AppTagUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppTags {
			t.Fatalf("expected type appTags, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "tag-1" {
			t.Fatalf("expected id tag-1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.VisibleInAppStore == nil {
			t.Fatalf("expected visibleInAppStore attribute to be set")
		}
		if !*payload.Data.Attributes.VisibleInAppStore {
			t.Fatalf("expected visibleInAppStore=true, got false")
		}
		assertAuthorized(t, req)
	}, response)

	visible := true
	attrs := AppTagUpdateAttributes{VisibleInAppStore: &visible}
	if _, err := client.UpdateAppTag(context.Background(), "tag-1", attrs); err != nil {
		t.Fatalf("UpdateAppTag() error: %v", err)
	}
}

func TestUpdateApp_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"app-1","attributes":{"name":"Example","bundleId":"com.example.app","sku":"SKU-1","primaryLocale":"en-US"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/apps/app-1" {
			t.Fatalf("expected path /v1/apps/app-1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload AppUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeApps {
			t.Fatalf("expected type apps, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "app-1" {
			t.Fatalf("expected id app-1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.BundleID == nil || payload.Data.Attributes.PrimaryLocale == nil {
			t.Fatalf("expected bundleId and primaryLocale attributes to be set")
		}
		assertAuthorized(t, req)
	}, response)

	bundleID := "com.example.app"
	primaryLocale := "en-US"
	attrs := AppUpdateAttributes{
		BundleID:      &bundleID,
		PrimaryLocale: &primaryLocale,
	}
	if _, err := client.UpdateApp(context.Background(), "app-1", attrs); err != nil {
		t.Fatalf("UpdateApp() error: %v", err)
	}
}

func TestCreateAppStoreVersionLocalization_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreVersionLocalizations" {
			t.Fatalf("expected path /v1/appStoreVersionLocalizations, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload AppStoreVersionLocalizationCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppStoreVersionLocalizations {
			t.Fatalf("expected type appStoreVersionLocalizations, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Locale != "en-US" {
			t.Fatalf("expected locale en-US, got %q", payload.Data.Attributes.Locale)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.AppStoreVersion == nil {
			t.Fatalf("expected appStoreVersion relationship")
		}
		if payload.Data.Relationships.AppStoreVersion.Data.ID != "version-1" {
			t.Fatalf("expected version id version-1, got %q", payload.Data.Relationships.AppStoreVersion.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := AppStoreVersionLocalizationAttributes{
		Locale:      "en-US",
		Description: "Hello",
	}
	if _, err := client.CreateAppStoreVersionLocalization(context.Background(), "version-1", attrs.CreateAttributes()); err != nil {
		t.Fatalf("CreateAppStoreVersionLocalization() error: %v", err)
	}
}

func TestUpdateAppStoreVersionLocalization_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"description":"Updated"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreVersionLocalizations/loc-1" {
			t.Fatalf("expected path /v1/appStoreVersionLocalizations/loc-1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var envelope map[string]any
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		data, _ := envelope["data"].(map[string]any)
		if data["type"] != string(ResourceTypeAppStoreVersionLocalizations) {
			t.Fatalf("expected type appStoreVersionLocalizations, got %v", data["type"])
		}
		if data["id"] != "loc-1" {
			t.Fatalf("expected id loc-1, got %v", data["id"])
		}
		attrs, _ := data["attributes"].(map[string]any)
		if _, ok := attrs["locale"]; ok {
			t.Fatalf("expected locale to be omitted from PATCH payload")
		}
		assertAuthorized(t, req)
	}, response)

	attrs := AppStoreVersionLocalizationAttributes{
		Locale:      "en-US", // should be ignored/omitted on update
		Description: "Updated",
	}
	if _, err := client.UpdateAppStoreVersionLocalization(context.Background(), "loc-1", attrs.UpdateAttributes()); err != nil {
		t.Fatalf("UpdateAppStoreVersionLocalization() error: %v", err)
	}
}

func TestUpdateAppStoreVersionLocalization_OmitsLocale(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"description":"Updated"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		if strings.Contains(string(body), `"locale"`) {
			t.Fatalf("expected request body to omit locale, got: %s", string(body))
		}
		assertAuthorized(t, req)
	}, response)

	attrs := AppStoreVersionLocalizationAttributes{
		Locale:      "en-US",
		Description: "Updated",
	}
	if _, err := client.UpdateAppStoreVersionLocalization(context.Background(), "loc-1", attrs.UpdateAttributes()); err != nil {
		t.Fatalf("UpdateAppStoreVersionLocalization() error: %v", err)
	}
}

func TestUpdateAppStoreVersionLocalizationFields_PreservesExplicitEmpty(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"description":"Updated","promotionalText":""}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch || req.URL.Path != "/v1/appStoreVersionLocalizations/loc-1" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		var envelope struct {
			Data struct {
				Type       string            `json:"type"`
				ID         string            `json:"id"`
				Attributes map[string]string `json:"attributes"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if envelope.Data.Type != string(ResourceTypeAppStoreVersionLocalizations) || envelope.Data.ID != "loc-1" {
			t.Fatalf("unexpected resource identity: %+v", envelope.Data)
		}
		if value, ok := envelope.Data.Attributes["promotionalText"]; !ok || value != "" {
			t.Fatalf("expected explicit empty promotionalText, got %+v", envelope.Data.Attributes)
		}
		if _, ok := envelope.Data.Attributes["keywords"]; ok {
			t.Fatalf("expected omitted keywords, got %+v", envelope.Data.Attributes)
		}
	}, response)

	if _, err := client.UpdateAppStoreVersionLocalizationFields(context.Background(), "loc-1", map[string]string{
		"description":     "Updated",
		"promotionalText": "",
	}); err != nil {
		t.Fatalf("UpdateAppStoreVersionLocalizationFields() error: %v", err)
	}
}

func TestCreateAppInfoLocalization_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appInfoLocalizations" {
			t.Fatalf("expected path /v1/appInfoLocalizations, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload AppInfoLocalizationCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppInfoLocalizations {
			t.Fatalf("expected type appInfoLocalizations, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Locale != "en-US" {
			t.Fatalf("expected locale en-US, got %q", payload.Data.Attributes.Locale)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.AppInfo == nil {
			t.Fatalf("expected appInfo relationship")
		}
		if payload.Data.Relationships.AppInfo.Data.ID != "app-info-1" {
			t.Fatalf("expected appInfo id app-info-1, got %q", payload.Data.Relationships.AppInfo.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := AppInfoLocalizationAttributes{
		Locale: "en-US",
		Name:   "Demo App",
	}
	if _, err := client.CreateAppInfoLocalization(context.Background(), "app-info-1", attrs.CreateAttributes()); err != nil {
		t.Fatalf("CreateAppInfoLocalization() error: %v", err)
	}
}

func TestUpdateAppInfoLocalization_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"name":"Updated"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appInfoLocalizations/loc-1" {
			t.Fatalf("expected path /v1/appInfoLocalizations/loc-1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var envelope map[string]any
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		data, _ := envelope["data"].(map[string]any)
		if data["type"] != string(ResourceTypeAppInfoLocalizations) {
			t.Fatalf("expected type appInfoLocalizations, got %v", data["type"])
		}
		if data["id"] != "loc-1" {
			t.Fatalf("expected id loc-1, got %v", data["id"])
		}
		attrs, _ := data["attributes"].(map[string]any)
		if _, ok := attrs["locale"]; ok {
			t.Fatalf("expected locale to be omitted from PATCH payload")
		}
		assertAuthorized(t, req)
	}, response)

	attrs := AppInfoLocalizationAttributes{
		Locale: "en-US", // should be ignored/omitted on update
		Name:   "Updated",
	}
	if _, err := client.UpdateAppInfoLocalization(context.Background(), "loc-1", attrs.UpdateAttributes()); err != nil {
		t.Fatalf("UpdateAppInfoLocalization() error: %v", err)
	}
}

func TestUpdateAppInfoLocalization_OmitsLocale(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"name":"Updated"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		if strings.Contains(string(body), `"locale"`) {
			t.Fatalf("expected request body to omit locale, got: %s", string(body))
		}
		assertAuthorized(t, req)
	}, response)

	attrs := AppInfoLocalizationAttributes{
		Locale: "en-US",
		Name:   "Updated",
	}
	if _, err := client.UpdateAppInfoLocalization(context.Background(), "loc-1", attrs.UpdateAttributes()); err != nil {
		t.Fatalf("UpdateAppInfoLocalization() error: %v", err)
	}
}

func TestUpdateAppInfoLocalizationFields_PreservesExplicitEmpty(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"name":"Updated","subtitle":""}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch || req.URL.Path != "/v1/appInfoLocalizations/loc-1" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		var envelope struct {
			Data struct {
				Type       string            `json:"type"`
				ID         string            `json:"id"`
				Attributes map[string]string `json:"attributes"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if envelope.Data.Type != string(ResourceTypeAppInfoLocalizations) || envelope.Data.ID != "loc-1" {
			t.Fatalf("unexpected resource identity: %+v", envelope.Data)
		}
		if value, ok := envelope.Data.Attributes["subtitle"]; !ok || value != "" {
			t.Fatalf("expected explicit empty subtitle, got %+v", envelope.Data.Attributes)
		}
		if _, ok := envelope.Data.Attributes["privacyPolicyUrl"]; ok {
			t.Fatalf("expected omitted privacyPolicyUrl, got %+v", envelope.Data.Attributes)
		}
	}, response)

	if _, err := client.UpdateAppInfoLocalizationFields(context.Background(), "loc-1", map[string]string{
		"name":     "Updated",
		"subtitle": "",
	}); err != nil {
		t.Fatalf("UpdateAppInfoLocalizationFields() error: %v", err)
	}
}

func TestGetAgeRatingDeclarationForAppStoreVersion(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	var seenPaths []string
	client := &Client{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				assertAuthorized(t, req)

				seenPaths = append(seenPaths, req.URL.Path)
				switch req.URL.Path {
				case "/v1/appStoreVersions/ver-1":
					if got := req.URL.Query().Get("include"); got != "app" {
						t.Fatalf("expected include=app, got %q", got)
					}
					return jsonResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"ver-1","attributes":{"appVersionState":"PENDING_DEVELOPER_RELEASE"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`), nil
				case "/v1/apps/app-1/appInfos":
					return jsonResponse(http.StatusOK, `{"data":[{"type":"appInfos","id":"info-draft","attributes":{"state":"PREPARE_FOR_SUBMISSION"}},{"type":"appInfos","id":"info-live","attributes":{"state":"PENDING_RELEASE"}}]}`), nil
				case "/v1/appInfos/info-live/ageRatingDeclaration":
					return jsonResponse(http.StatusOK, `{"data":{"type":"ageRatingDeclarations","id":"age-2","attributes":{"gambling":true}}}`), nil
				default:
					t.Fatalf("unexpected path %s", req.URL.Path)
					return nil, nil
				}
			}),
		},
		keyID:      "KEY123",
		issuerID:   "ISS456",
		privateKey: key,
	}

	if _, err := client.GetAgeRatingDeclarationForAppStoreVersion(context.Background(), "ver-1"); err != nil {
		t.Fatalf("GetAgeRatingDeclarationForAppStoreVersion() error: %v", err)
	}
	if len(seenPaths) != 3 {
		t.Fatalf("expected 3 requests, got %d (%v)", len(seenPaths), seenPaths)
	}
}

func TestUpdateAgeRatingDeclaration(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"ageRatingDeclarations","id":"age-3","attributes":{"gambling":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/ageRatingDeclarations/age-3" {
			t.Fatalf("expected path /v1/ageRatingDeclarations/age-3, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload AgeRatingDeclarationUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeAgeRatingDeclarations {
			t.Fatalf("expected type ageRatingDeclarations, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "age-3" {
			t.Fatalf("expected id age-3, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes.Gambling == nil || !*payload.Data.Attributes.Gambling {
			t.Fatalf("expected gambling=true in request")
		}
		if payload.Data.Attributes.SocialMedia == nil || payload.Data.Attributes.SocialMedia.Value == nil || !*payload.Data.Attributes.SocialMedia.Value {
			t.Fatalf("expected socialMedia=true in request")
		}
		if payload.Data.Attributes.SocialMediaAgeRestricted == nil || payload.Data.Attributes.SocialMediaAgeRestricted.Value == nil || *payload.Data.Attributes.SocialMediaAgeRestricted.Value {
			t.Fatalf("expected socialMediaAgeRestricted=false in request")
		}
		assertAuthorized(t, req)
	}, response)

	attrs := AgeRatingDeclarationAttributes{
		Gambling:                 func() *bool { value := true; return &value }(),
		SocialMedia:              &NullableBool{Value: func() *bool { value := true; return &value }()},
		SocialMediaAgeRestricted: &NullableBool{Value: func() *bool { value := false; return &value }()},
	}
	if _, err := client.UpdateAgeRatingDeclaration(context.Background(), "age-3", attrs); err != nil {
		t.Fatalf("UpdateAgeRatingDeclaration() error: %v", err)
	}
}

func TestGetFeedback_BuildsQuery(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"betaFeedbackScreenshotSubmissions","id":"1","attributes":{"createdDate":"2026-01-20T00:00:00Z","comment":"Nice","email":"tester@example.com"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.Path != "/v1/apps/123/betaFeedbackScreenshotSubmissions" {
			t.Fatalf("expected feedback path, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[deviceModel]") != "iPhone15,3" {
			t.Fatalf("expected deviceModel filter, got %q", values.Get("filter[deviceModel]"))
		}
		if values.Get("filter[osVersion]") != "17.2" {
			t.Fatalf("expected osVersion filter, got %q", values.Get("filter[osVersion]"))
		}
		if values.Get("filter[appPlatform]") != "IOS,MAC_OS" {
			t.Fatalf("expected appPlatform filter, got %q", values.Get("filter[appPlatform]"))
		}
		if values.Get("filter[devicePlatform]") != "TV_OS" {
			t.Fatalf("expected devicePlatform filter, got %q", values.Get("filter[devicePlatform]"))
		}
		if values.Get("filter[build]") != "build-1" {
			t.Fatalf("expected build filter, got %q", values.Get("filter[build]"))
		}
		if values.Get("filter[build.preReleaseVersion]") != "pre-1" {
			t.Fatalf("expected preRelease filter, got %q", values.Get("filter[build.preReleaseVersion]"))
		}
		if values.Get("filter[tester]") != "tester-1" {
			t.Fatalf("expected tester filter, got %q", values.Get("filter[tester]"))
		}
		if values.Get("sort") != "-createdDate" {
			t.Fatalf("expected sort=-createdDate, got %q", values.Get("sort"))
		}
		if values.Get("limit") != "10" {
			t.Fatalf("expected limit=10, got %q", values.Get("limit"))
		}
		assertAuthorized(t, req)
	}, response)

	opts := []FeedbackOption{
		WithFeedbackDeviceModels([]string{"iPhone15,3"}),
		WithFeedbackOSVersions([]string{"17.2"}),
		WithFeedbackAppPlatforms([]string{"ios", "mac_os"}),
		WithFeedbackDevicePlatforms([]string{"tv_os"}),
		WithFeedbackBuildIDs([]string{"build-1"}),
		WithFeedbackBuildPreReleaseVersionIDs([]string{"pre-1"}),
		WithFeedbackTesterIDs([]string{"tester-1"}),
		Limit[FeedbackOption](10),
		WithFeedbackSort("-createdDate"),
	}

	if _, err := client.GetFeedback(context.Background(), "123", opts...); err != nil {
		t.Fatalf("GetFeedback() error: %v", err)
	}
}

func TestGetFeedback_IncludesScreenshots(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"betaFeedbackScreenshotSubmissions","id":"1","attributes":{"createdDate":"2026-01-20T00:00:00Z","comment":"Nice","email":"tester@example.com","deviceModel":"iPhone17,1","osVersion":"18.0","locale":"en-US","timeZone":"America/Los_Angeles","architecture":"arm64","connectionType":"WIFI","pairedAppleWatch":"Watch7,1","appUptimeInMilliseconds":1234,"diskBytesAvailable":2000,"diskBytesTotal":4000,"batteryPercentage":85,"screenWidthInPoints":430,"screenHeightInPoints":932,"appPlatform":"IOS","devicePlatform":"IOS","deviceFamily":"IPHONE","buildBundleId":"com.example.app","screenshots":[{"url":"https://example.com/shot.png","width":320,"height":640,"expirationDate":"2026-01-21T00:00:00Z"}]},"relationships":{"build":{"data":{"type":"builds","id":"build-1"}},"tester":{"data":{"type":"betaTesters","id":"tester-1"}}}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/123/betaFeedbackScreenshotSubmissions" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		values := req.URL.Query()
		if len(values) != 1 {
			t.Fatalf("expected only the feedback sparse fieldset, got %q", values.Encode())
		}
		expected := "createdDate,comment,email,deviceModel,osVersion,locale,timeZone,architecture,connectionType,pairedAppleWatch,appUptimeInMilliseconds,diskBytesAvailable,diskBytesTotal,batteryPercentage,screenWidthInPoints,screenHeightInPoints,appPlatform,devicePlatform,deviceFamily,buildBundleId,screenshots,build,tester"
		if values.Get("fields[betaFeedbackScreenshotSubmissions]") != expected {
			t.Fatalf("expected screenshot fields, got %q", values.Get("fields[betaFeedbackScreenshotSubmissions]"))
		}
		assertAuthorized(t, req)
	}, response)

	feedback, err := client.GetFeedback(context.Background(), "123", WithFeedbackIncludeScreenshots())
	if err != nil {
		t.Fatalf("GetFeedback() error: %v", err)
	}
	if len(feedback.Data) != 1 {
		t.Fatalf("feedback count = %d, want 1", len(feedback.Data))
	}
	attributes := feedback.Data[0].Attributes
	if attributes.Locale != "en-US" || attributes.TimeZone != "America/Los_Angeles" || attributes.Architecture != "arm64" {
		t.Fatalf("environment attributes were not decoded: %+v", attributes)
	}
	if attributes.ConnectionType != DeviceConnectionType("WIFI") || attributes.PairedAppleWatch != "Watch7,1" {
		t.Fatalf("device attributes were not decoded: %+v", attributes)
	}
	if attributes.AppUptimeInMilliseconds != 1234 || attributes.DiskBytesAvailable != 2000 || attributes.DiskBytesTotal != 4000 {
		t.Fatalf("runtime attributes were not decoded: %+v", attributes)
	}
	if attributes.BatteryPercentage != 85 || attributes.ScreenWidthInPoints != 430 || attributes.ScreenHeightInPoints != 932 {
		t.Fatalf("screen and battery attributes were not decoded: %+v", attributes)
	}
	if attributes.DeviceFamily != DeviceFamily("IPHONE") || attributes.BuildBundleID != "com.example.app" {
		t.Fatalf("family and bundle attributes were not decoded: %+v", attributes)
	}
	if len(attributes.Screenshots) != 1 || attributes.Screenshots[0].URL != "https://example.com/shot.png" {
		t.Fatalf("screenshots were not decoded: %+v", attributes.Screenshots)
	}
	var relationships map[string]struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(feedback.Data[0].Relationships, &relationships); err != nil {
		t.Fatalf("failed to decode relationships: %v", err)
	}
	if relationships["build"].Data.ID != "build-1" || relationships["tester"].Data.ID != "tester-1" {
		t.Fatalf("relationships were not preserved: %+v", relationships)
	}
}

func TestGetCrashes_BuildsQuery(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"betaFeedbackCrashSubmissions","id":"1","attributes":{"createdDate":"2026-01-20T00:00:00Z","comment":"Crash","email":"tester@example.com","crashLog":"stack"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.Path != "/v1/apps/123/betaFeedbackCrashSubmissions" {
			t.Fatalf("expected crashes path, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[deviceModel]") != "iPhone16,1" {
			t.Fatalf("expected deviceModel filter, got %q", values.Get("filter[deviceModel]"))
		}
		if values.Get("filter[osVersion]") != "18.0" {
			t.Fatalf("expected osVersion filter, got %q", values.Get("filter[osVersion]"))
		}
		if values.Get("filter[appPlatform]") != "IOS" {
			t.Fatalf("expected appPlatform filter, got %q", values.Get("filter[appPlatform]"))
		}
		if values.Get("filter[devicePlatform]") != "MAC_OS" {
			t.Fatalf("expected devicePlatform filter, got %q", values.Get("filter[devicePlatform]"))
		}
		if values.Get("filter[build]") != "build-2" {
			t.Fatalf("expected build filter, got %q", values.Get("filter[build]"))
		}
		if values.Get("filter[build.preReleaseVersion]") != "pre-2" {
			t.Fatalf("expected preRelease filter, got %q", values.Get("filter[build.preReleaseVersion]"))
		}
		if values.Get("filter[tester]") != "tester-2" {
			t.Fatalf("expected tester filter, got %q", values.Get("filter[tester]"))
		}
		if values.Get("sort") != "createdDate" {
			t.Fatalf("expected sort=createdDate, got %q", values.Get("sort"))
		}
		if values.Get("limit") != "5" {
			t.Fatalf("expected limit=5, got %q", values.Get("limit"))
		}
		assertAuthorized(t, req)
	}, response)

	opts := []CrashOption{
		WithCrashDeviceModels([]string{"iPhone16,1"}),
		WithCrashOSVersions([]string{"18.0"}),
		WithCrashAppPlatforms([]string{"ios"}),
		WithCrashDevicePlatforms([]string{"mac_os"}),
		WithCrashBuildIDs([]string{"build-2"}),
		WithCrashBuildPreReleaseVersionIDs([]string{"pre-2"}),
		WithCrashTesterIDs([]string{"tester-2"}),
		Limit[CrashOption](5),
		WithCrashSort("createdDate"),
	}

	if _, err := client.GetCrashes(context.Background(), "123", opts...); err != nil {
		t.Fatalf("GetCrashes() error: %v", err)
	}
}

func TestGetReviews_BuildsQuery(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"customerReviews","id":"1","attributes":{"rating":5,"title":"Great","body":"Nice","reviewerNickname":"Tester","createdDate":"2026-01-20T00:00:00Z","territory":"US"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.URL.Path != "/v1/apps/123/customerReviews" {
			t.Fatalf("expected reviews path, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[rating]") != "5" {
			t.Fatalf("expected rating filter, got %q", values.Get("filter[rating]"))
		}
		if values.Get("filter[territory]") != "US" {
			t.Fatalf("expected territory filter, got %q", values.Get("filter[territory]"))
		}
		if values.Get("sort") != "-createdDate" {
			t.Fatalf("expected sort=-createdDate, got %q", values.Get("sort"))
		}
		if values.Get("limit") != "25" {
			t.Fatalf("expected limit=25, got %q", values.Get("limit"))
		}
		assertAuthorized(t, req)
	}, response)

	opts := []ReviewOption{
		WithRatings([]int{5}),
		WithTerritory("us"),
		WithReviewSort("-createdDate"),
		Limit[ReviewOption](25),
	}

	if _, err := client.GetReviews(context.Background(), "123", opts...); err != nil {
		t.Fatalf("GetReviews() error: %v", err)
	}
}

func TestGetAppScreenshotSets(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"SET_123","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets" {
			t.Fatalf("expected path /v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppScreenshotSets(context.Background(), "LOC_123")
	if err != nil {
		t.Fatalf("GetAppScreenshotSets() error: %v", err)
	}
	if len(result.Data) != 1 {
		t.Fatalf("expected 1 set, got %d", len(result.Data))
	}
}

func TestGetAppScreenshotSet(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appScreenshotSets","id":"SET_123","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appScreenshotSets/SET_123" {
			t.Fatalf("expected path /v1/appScreenshotSets/SET_123, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppScreenshotSet(context.Background(), "SET_123")
	if err != nil {
		t.Fatalf("GetAppScreenshotSet() error: %v", err)
	}
	if result.Data.ID != "SET_123" {
		t.Fatalf("expected set ID SET_123, got %s", result.Data.ID)
	}
}

func TestCreateAppScreenshotSet(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appScreenshotSets","id":"SET_123","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appScreenshotSets" {
			t.Fatalf("expected path /v1/appScreenshotSets, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.CreateAppScreenshotSet(context.Background(), "LOC_123", "APP_IPHONE_65")
	if err != nil {
		t.Fatalf("CreateAppScreenshotSet() error: %v", err)
	}
	if result.Data.ID != "SET_123" {
		t.Fatalf("expected set ID SET_123, got %s", result.Data.ID)
	}
}

func TestCreateAppScreenshotSetForCustomProductPageLocalization(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appScreenshotSets","id":"SET_CPP_123","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appScreenshotSets" {
			t.Fatalf("expected path /v1/appScreenshotSets, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)

		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}

		data, ok := payload["data"].(map[string]any)
		if !ok {
			t.Fatalf("expected object data payload, got %T", payload["data"])
		}
		relationships, ok := data["relationships"].(map[string]any)
		if !ok {
			t.Fatalf("expected relationships payload, got %T", data["relationships"])
		}
		customRel, ok := relationships["appCustomProductPageLocalization"].(map[string]any)
		if !ok {
			t.Fatalf("expected appCustomProductPageLocalization relationship, got %+v", relationships)
		}
		customData, ok := customRel["data"].(map[string]any)
		if !ok {
			t.Fatalf("expected appCustomProductPageLocalization.data object, got %T", customRel["data"])
		}
		if customData["type"] != "appCustomProductPageLocalizations" {
			t.Fatalf("expected relationship type appCustomProductPageLocalizations, got %#v", customData["type"])
		}
		if customData["id"] != "CPP_LOC_123" {
			t.Fatalf("expected relationship id CPP_LOC_123, got %#v", customData["id"])
		}
		if _, exists := relationships["appStoreVersionLocalization"]; exists {
			t.Fatalf("expected appStoreVersionLocalization to be omitted for custom page localization")
		}
	}, response)

	result, err := client.CreateAppScreenshotSetForCustomProductPageLocalization(context.Background(), "CPP_LOC_123", "APP_IPHONE_65")
	if err != nil {
		t.Fatalf("CreateAppScreenshotSetForCustomProductPageLocalization() error: %v", err)
	}
	if result.Data.ID != "SET_CPP_123" {
		t.Fatalf("expected set ID SET_CPP_123, got %s", result.Data.ID)
	}
}

func TestCreateAppScreenshotSetForExperimentTreatmentLocalization(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appScreenshotSets","id":"SET_TREATMENT_123","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appScreenshotSets" {
			t.Fatalf("expected path /v1/appScreenshotSets, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)

		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}

		data, ok := payload["data"].(map[string]any)
		if !ok {
			t.Fatalf("expected object data payload, got %T", payload["data"])
		}
		relationships, ok := data["relationships"].(map[string]any)
		if !ok {
			t.Fatalf("expected relationships payload, got %T", data["relationships"])
		}
		treatmentRel, ok := relationships["appStoreVersionExperimentTreatmentLocalization"].(map[string]any)
		if !ok {
			t.Fatalf("expected appStoreVersionExperimentTreatmentLocalization relationship, got %+v", relationships)
		}
		treatmentData, ok := treatmentRel["data"].(map[string]any)
		if !ok {
			t.Fatalf("expected appStoreVersionExperimentTreatmentLocalization.data object, got %T", treatmentRel["data"])
		}
		if treatmentData["type"] != "appStoreVersionExperimentTreatmentLocalizations" {
			t.Fatalf("expected relationship type appStoreVersionExperimentTreatmentLocalizations, got %#v", treatmentData["type"])
		}
		if treatmentData["id"] != "TREATMENT_LOC_123" {
			t.Fatalf("expected relationship id TREATMENT_LOC_123, got %#v", treatmentData["id"])
		}
		if _, exists := relationships["appStoreVersionLocalization"]; exists {
			t.Fatalf("expected appStoreVersionLocalization to be omitted for treatment localization")
		}
		if _, exists := relationships["appCustomProductPageLocalization"]; exists {
			t.Fatalf("expected appCustomProductPageLocalization to be omitted for treatment localization")
		}
	}, response)

	result, err := client.CreateAppScreenshotSetForExperimentTreatmentLocalization(context.Background(), "TREATMENT_LOC_123", "APP_IPHONE_65")
	if err != nil {
		t.Fatalf("CreateAppScreenshotSetForExperimentTreatmentLocalization() error: %v", err)
	}
	if result.Data.ID != "SET_TREATMENT_123" {
		t.Fatalf("expected set ID SET_TREATMENT_123, got %s", result.Data.ID)
	}
}

func TestGetAppScreenshots(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"SHOT_123","attributes":{"fileName":"shot.png","fileSize":1024}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appScreenshotSets/SET_123/appScreenshots" {
			t.Fatalf("expected path /v1/appScreenshotSets/SET_123/appScreenshots, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppScreenshots(context.Background(), "SET_123")
	if err != nil {
		t.Fatalf("GetAppScreenshots() error: %v", err)
	}
	if len(result.Data) != 1 {
		t.Fatalf("expected 1 screenshot, got %d", len(result.Data))
	}
}

func TestGetAppScreenshot(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"SHOT_123","attributes":{"fileName":"shot.png","fileSize":1024}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appScreenshots/SHOT_123" {
			t.Fatalf("expected path /v1/appScreenshots/SHOT_123, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppScreenshot(context.Background(), "SHOT_123")
	if err != nil {
		t.Fatalf("GetAppScreenshot() error: %v", err)
	}
	if result.Data.ID != "SHOT_123" {
		t.Fatalf("expected screenshot ID SHOT_123, got %s", result.Data.ID)
	}
}

func TestCreateAppScreenshot(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appScreenshots","id":"SHOT_123","attributes":{"fileName":"shot.png","fileSize":1024,"uploadOperations":[{"method":"PUT","url":"https://example.com/upload","length":1024,"offset":0}]}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appScreenshots" {
			t.Fatalf("expected path /v1/appScreenshots, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.CreateAppScreenshot(context.Background(), "SET_123", "shot.png", 1024)
	if err != nil {
		t.Fatalf("CreateAppScreenshot() error: %v", err)
	}
	if result.Data.ID != "SHOT_123" {
		t.Fatalf("expected screenshot ID SHOT_123, got %s", result.Data.ID)
	}
}

func TestUpdateAppScreenshot(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"SHOT_123","attributes":{"uploaded":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appScreenshots/SHOT_123" {
			t.Fatalf("expected path /v1/appScreenshots/SHOT_123, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	uploaded := true
	result, err := client.UpdateAppScreenshot(context.Background(), "SHOT_123", uploaded, "abc123")
	if err != nil {
		t.Fatalf("UpdateAppScreenshot() error: %v", err)
	}
	if result.Data.ID != "SHOT_123" {
		t.Fatalf("expected screenshot ID SHOT_123, got %s", result.Data.ID)
	}
}

func TestGetAppPreviewSets(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"appPreviewSets","id":"SET_123","attributes":{"previewType":"IPHONE_65"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreVersionLocalizations/LOC_123/appPreviewSets" {
			t.Fatalf("expected path /v1/appStoreVersionLocalizations/LOC_123/appPreviewSets, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppPreviewSets(context.Background(), "LOC_123")
	if err != nil {
		t.Fatalf("GetAppPreviewSets() error: %v", err)
	}
	if len(result.Data) != 1 {
		t.Fatalf("expected 1 set, got %d", len(result.Data))
	}
}

func TestGetAppPreviewSet(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appPreviewSets","id":"SET_123","attributes":{"previewType":"IPHONE_65"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviewSets/SET_123" {
			t.Fatalf("expected path /v1/appPreviewSets/SET_123, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppPreviewSet(context.Background(), "SET_123")
	if err != nil {
		t.Fatalf("GetAppPreviewSet() error: %v", err)
	}
	if result.Data.ID != "SET_123" {
		t.Fatalf("expected set ID SET_123, got %s", result.Data.ID)
	}
}

func TestCreateAppPreviewSet(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"SET_123","attributes":{"previewType":"IPHONE_65"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviewSets" {
			t.Fatalf("expected path /v1/appPreviewSets, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.CreateAppPreviewSet(context.Background(), "LOC_123", "IPHONE_65")
	if err != nil {
		t.Fatalf("CreateAppPreviewSet() error: %v", err)
	}
	if result.Data.ID != "SET_123" {
		t.Fatalf("expected set ID SET_123, got %s", result.Data.ID)
	}
}

func TestCreateAppPreviewSetForCustomProductPageLocalization(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appPreviewSets","id":"SET_CPP_123","attributes":{"previewType":"IPHONE_65"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviewSets" {
			t.Fatalf("expected path /v1/appPreviewSets, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)

		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}

		data, ok := payload["data"].(map[string]any)
		if !ok {
			t.Fatalf("expected object data payload, got %T", payload["data"])
		}
		relationships, ok := data["relationships"].(map[string]any)
		if !ok {
			t.Fatalf("expected relationships payload, got %T", data["relationships"])
		}
		customRel, ok := relationships["appCustomProductPageLocalization"].(map[string]any)
		if !ok {
			t.Fatalf("expected appCustomProductPageLocalization relationship, got %+v", relationships)
		}
		customData, ok := customRel["data"].(map[string]any)
		if !ok {
			t.Fatalf("expected appCustomProductPageLocalization.data object, got %T", customRel["data"])
		}
		if customData["type"] != "appCustomProductPageLocalizations" {
			t.Fatalf("expected relationship type appCustomProductPageLocalizations, got %#v", customData["type"])
		}
		if customData["id"] != "CPP_LOC_123" {
			t.Fatalf("expected relationship id CPP_LOC_123, got %#v", customData["id"])
		}
		if _, exists := relationships["appStoreVersionLocalization"]; exists {
			t.Fatalf("expected appStoreVersionLocalization to be omitted for custom page localization")
		}
	}, response)

	result, err := client.CreateAppPreviewSetForCustomProductPageLocalization(context.Background(), "CPP_LOC_123", "IPHONE_65")
	if err != nil {
		t.Fatalf("CreateAppPreviewSetForCustomProductPageLocalization() error: %v", err)
	}
	if result.Data.ID != "SET_CPP_123" {
		t.Fatalf("expected set ID SET_CPP_123, got %s", result.Data.ID)
	}
}

func TestGetAppPreviews(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"appPreviews","id":"PREVIEW_123","attributes":{"fileName":"preview.mov","fileSize":2048}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviewSets/SET_123/appPreviews" {
			t.Fatalf("expected path /v1/appPreviewSets/SET_123/appPreviews, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppPreviews(context.Background(), "SET_123")
	if err != nil {
		t.Fatalf("GetAppPreviews() error: %v", err)
	}
	if len(result.Data) != 1 {
		t.Fatalf("expected 1 preview, got %d", len(result.Data))
	}
}

func TestGetAppPreviewsUsesNextURL(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"appPreviews","id":"PREVIEW_456","attributes":{"fileName":"later.mov"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviewSets/SET_123/appPreviews" || req.URL.RawQuery != "cursor=next" {
			t.Fatalf("expected next page path and query, got %s", req.URL.RequestURI())
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppPreviews(
		context.Background(),
		"SET_123",
		WithAppPreviewsNextURL("https://api.appstoreconnect.apple.com/v1/appPreviewSets/SET_123/appPreviews?cursor=next"),
	)
	if err != nil {
		t.Fatalf("GetAppPreviews() error: %v", err)
	}
	if len(result.Data) != 1 || result.Data[0].ID != "PREVIEW_456" {
		t.Fatalf("unexpected previews response: %+v", result.Data)
	}
}

func TestGetAppPreviewsRejectsUntrustedNextURL(t *testing.T) {
	client := newTestClient(t, func(req *http.Request) {
		t.Fatalf("unexpected request: %s", req.URL.String())
	}, jsonResponse(http.StatusInternalServerError, `{}`))

	_, err := client.GetAppPreviews(
		context.Background(),
		"SET_123",
		WithAppPreviewsNextURL("https://example.com/v1/appPreviews?cursor=next"),
	)
	if err == nil || !strings.Contains(err.Error(), "untrusted host") {
		t.Fatalf("GetAppPreviews() error = %v, want untrusted next URL rejection", err)
	}
}

func TestGetAppPreview(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appPreviews","id":"PREVIEW_123","attributes":{"fileName":"preview.mov","fileSize":2048}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviews/PREVIEW_123" {
			t.Fatalf("expected path /v1/appPreviews/PREVIEW_123, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetAppPreview(context.Background(), "PREVIEW_123")
	if err != nil {
		t.Fatalf("GetAppPreview() error: %v", err)
	}
	if result.Data.ID != "PREVIEW_123" {
		t.Fatalf("expected preview ID PREVIEW_123, got %s", result.Data.ID)
	}
}

func TestCreateAppPreview(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appPreviews","id":"PREVIEW_123","attributes":{"fileName":"preview.mov","fileSize":2048,"mimeType":"video/quicktime","uploadOperations":[{"method":"PUT","url":"https://example.com/upload","length":2048,"offset":0}]}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviews" {
			t.Fatalf("expected path /v1/appPreviews, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.CreateAppPreview(context.Background(), "SET_123", "preview.mov", 2048, "video/quicktime")
	if err != nil {
		t.Fatalf("CreateAppPreview() error: %v", err)
	}
	if result.Data.ID != "PREVIEW_123" {
		t.Fatalf("expected preview ID PREVIEW_123, got %s", result.Data.ID)
	}
}

func TestUpdateAppPreview(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appPreviews","id":"PREVIEW_123","attributes":{"uploaded":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviews/PREVIEW_123" {
			t.Fatalf("expected path /v1/appPreviews/PREVIEW_123, got %s", req.URL.Path)
		}
		payload := decodeRequestBody(t, req)
		data := requireMap(t, payload["data"], "data")
		attrs := requireMap(t, data["attributes"], "data.attributes")
		if requireString(t, attrs["sourceFileChecksum"], "sourceFileChecksum") != "def456" {
			t.Fatalf("unexpected sourceFileChecksum %v", attrs["sourceFileChecksum"])
		}
		if !requireBool(t, attrs["uploaded"], "uploaded") {
			t.Fatalf("expected uploaded true")
		}
		assertAuthorized(t, req)
	}, response)

	uploaded := true
	result, err := client.UpdateAppPreview(context.Background(), "PREVIEW_123", uploaded, "def456")
	if err != nil {
		t.Fatalf("UpdateAppPreview() error: %v", err)
	}
	if result.Data.ID != "PREVIEW_123" {
		t.Fatalf("expected preview ID PREVIEW_123, got %s", result.Data.ID)
	}
}

func TestSetAppPreviewFrameTimeCode(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appPreviews","id":"PREVIEW_123","attributes":{"previewFrameTimeCode":"00:00:01:00"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appPreviews/PREVIEW_123" {
			t.Fatalf("expected path /v1/appPreviews/PREVIEW_123, got %s", req.URL.Path)
		}
		payload := decodeRequestBody(t, req)
		data := requireMap(t, payload["data"], "data")
		attrs := requireMap(t, data["attributes"], "data.attributes")
		if requireString(t, attrs["previewFrameTimeCode"], "previewFrameTimeCode") != "00:00:01:00" {
			t.Fatalf("unexpected previewFrameTimeCode %v", attrs["previewFrameTimeCode"])
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.SetAppPreviewFrameTimeCode(context.Background(), "PREVIEW_123", "00:00:01:00")
	if err != nil {
		t.Fatalf("SetAppPreviewFrameTimeCode() error: %v", err)
	}
	if result.Data.ID != "PREVIEW_123" {
		t.Fatalf("expected preview ID PREVIEW_123, got %s", result.Data.ID)
	}
}

func TestCreateAccessibilityDeclaration(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"accessibilityDeclarations","id":"decl-1","attributes":{"deviceFamily":"IPHONE"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/accessibilityDeclarations" {
			t.Fatalf("expected path /v1/accessibilityDeclarations, got %s", req.URL.Path)
		}
		var payload AccessibilityDeclarationCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAccessibilityDeclarations {
			t.Fatalf("expected type accessibilityDeclarations, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.DeviceFamily != DeviceFamilyIPhone {
			t.Fatalf("expected device family IPHONE, got %q", payload.Data.Attributes.DeviceFamily)
		}
		if payload.Data.Attributes.SupportsVoiceover == nil || !*payload.Data.Attributes.SupportsVoiceover {
			t.Fatalf("expected supportsVoiceover true, got %+v", payload.Data.Attributes.SupportsVoiceover)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.App == nil {
			t.Fatalf("expected app relationship")
		}
		if payload.Data.Relationships.App.Data.Type != ResourceTypeApps || payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("unexpected relationship: %+v", payload.Data.Relationships.App.Data)
		}
		assertAuthorized(t, req)
	}, response)

	supportsVoiceover := true
	attrs := AccessibilityDeclarationCreateAttributes{
		DeviceFamily:      DeviceFamilyIPhone,
		SupportsVoiceover: &supportsVoiceover,
	}
	if _, err := client.CreateAccessibilityDeclaration(context.Background(), "app-1", attrs); err != nil {
		t.Fatalf("CreateAccessibilityDeclaration() error: %v", err)
	}
}

func TestUpdateAccessibilityDeclaration(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"accessibilityDeclarations","id":"decl-1","attributes":{"deviceFamily":"IPHONE"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/accessibilityDeclarations/decl-1" {
			t.Fatalf("expected path /v1/accessibilityDeclarations/decl-1, got %s", req.URL.Path)
		}
		var payload AccessibilityDeclarationUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAccessibilityDeclarations || payload.Data.ID != "decl-1" {
			t.Fatalf("unexpected payload: %+v", payload.Data)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Publish == nil || !*payload.Data.Attributes.Publish {
			t.Fatalf("expected publish true, got %+v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	publish := true
	attrs := AccessibilityDeclarationUpdateAttributes{Publish: &publish}
	if _, err := client.UpdateAccessibilityDeclaration(context.Background(), "decl-1", attrs); err != nil {
		t.Fatalf("UpdateAccessibilityDeclaration() error: %v", err)
	}
}

func TestCreateAppStoreReviewAttachment(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf","fileSize":123}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreReviewAttachments" {
			t.Fatalf("expected path /v1/appStoreReviewAttachments, got %s", req.URL.Path)
		}
		var payload AppStoreReviewAttachmentCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppStoreReviewAttachments {
			t.Fatalf("expected type appStoreReviewAttachments, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.FileName != "review.pdf" || payload.Data.Attributes.FileSize != 123 {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.AppStoreReviewDetail == nil {
			t.Fatalf("expected review detail relationship")
		}
		if payload.Data.Relationships.AppStoreReviewDetail.Data.Type != ResourceTypeAppStoreReviewDetails {
			t.Fatalf("expected relationship type appStoreReviewDetails, got %q", payload.Data.Relationships.AppStoreReviewDetail.Data.Type)
		}
		if payload.Data.Relationships.AppStoreReviewDetail.Data.ID != "detail-1" {
			t.Fatalf("expected relationship id detail-1, got %q", payload.Data.Relationships.AppStoreReviewDetail.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateAppStoreReviewAttachment(context.Background(), "detail-1", "review.pdf", 123); err != nil {
		t.Fatalf("CreateAppStoreReviewAttachment() error: %v", err)
	}
}

func TestUpdateAppStoreReviewAttachment(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"uploaded":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreReviewAttachments/att-1" {
			t.Fatalf("expected path /v1/appStoreReviewAttachments/att-1, got %s", req.URL.Path)
		}
		var payload AppStoreReviewAttachmentUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppStoreReviewAttachments || payload.Data.ID != "att-1" {
			t.Fatalf("unexpected payload: %+v", payload.Data)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Uploaded == nil || !*payload.Data.Attributes.Uploaded {
			t.Fatalf("expected uploaded true, got %+v", payload.Data.Attributes)
		}
		if payload.Data.Attributes.SourceFileChecksum == nil || *payload.Data.Attributes.SourceFileChecksum != "abcd1234" {
			t.Fatalf("expected checksum abcd1234, got %+v", payload.Data.Attributes.SourceFileChecksum)
		}
		assertAuthorized(t, req)
	}, response)

	uploaded := true
	checksum := "abcd1234"
	attrs := AppStoreReviewAttachmentUpdateAttributes{
		SourceFileChecksum: &checksum,
		Uploaded:           &uploaded,
	}
	if _, err := client.UpdateAppStoreReviewAttachment(context.Background(), "att-1", attrs); err != nil {
		t.Fatalf("UpdateAppStoreReviewAttachment() error: %v", err)
	}
}

func TestCreateRoutingAppCoverage(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"routingAppCoverages","id":"cover-1","attributes":{"fileName":"coverage.geojson","fileSize":123}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/routingAppCoverages" {
			t.Fatalf("expected path /v1/routingAppCoverages, got %s", req.URL.Path)
		}
		var payload RoutingAppCoverageCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeRoutingAppCoverages {
			t.Fatalf("expected type routingAppCoverages, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.FileName != "coverage.geojson" || payload.Data.Attributes.FileSize != 123 {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.AppStoreVersion == nil {
			t.Fatalf("expected app store version relationship")
		}
		if payload.Data.Relationships.AppStoreVersion.Data.Type != ResourceTypeAppStoreVersions {
			t.Fatalf("expected relationship type appStoreVersions, got %q", payload.Data.Relationships.AppStoreVersion.Data.Type)
		}
		if payload.Data.Relationships.AppStoreVersion.Data.ID != "version-1" {
			t.Fatalf("expected relationship id version-1, got %q", payload.Data.Relationships.AppStoreVersion.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateRoutingAppCoverage(context.Background(), "version-1", "coverage.geojson", 123); err != nil {
		t.Fatalf("CreateRoutingAppCoverage() error: %v", err)
	}
}

func TestUpdateRoutingAppCoverage(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"routingAppCoverages","id":"cover-1","attributes":{"uploaded":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/routingAppCoverages/cover-1" {
			t.Fatalf("expected path /v1/routingAppCoverages/cover-1, got %s", req.URL.Path)
		}
		var payload RoutingAppCoverageUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeRoutingAppCoverages || payload.Data.ID != "cover-1" {
			t.Fatalf("unexpected payload: %+v", payload.Data)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Uploaded == nil || !*payload.Data.Attributes.Uploaded {
			t.Fatalf("expected uploaded true, got %+v", payload.Data.Attributes)
		}
		if payload.Data.Attributes.SourceFileChecksum == nil || *payload.Data.Attributes.SourceFileChecksum != "abcd1234" {
			t.Fatalf("expected checksum abcd1234, got %+v", payload.Data.Attributes.SourceFileChecksum)
		}
		assertAuthorized(t, req)
	}, response)

	uploaded := true
	checksum := "abcd1234"
	attrs := RoutingAppCoverageUpdateAttributes{
		SourceFileChecksum: &checksum,
		Uploaded:           &uploaded,
	}
	if _, err := client.UpdateRoutingAppCoverage(context.Background(), "cover-1", attrs); err != nil {
		t.Fatalf("UpdateRoutingAppCoverage() error: %v", err)
	}
}

func TestCreateAppEncryptionDeclaration(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appEncryptionDeclarations","id":"decl-1","attributes":{"appDescription":"Uses TLS"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appEncryptionDeclarations" {
			t.Fatalf("expected path /v1/appEncryptionDeclarations, got %s", req.URL.Path)
		}
		var payload AppEncryptionDeclarationCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppEncryptionDeclarations {
			t.Fatalf("expected type appEncryptionDeclarations, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.AppDescription != "Uses TLS" {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.App == nil {
			t.Fatalf("expected app relationship")
		}
		if payload.Data.Relationships.App.Data.Type != ResourceTypeApps {
			t.Fatalf("expected relationship type apps, got %q", payload.Data.Relationships.App.Data.Type)
		}
		if payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("expected relationship id app-1, got %q", payload.Data.Relationships.App.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := AppEncryptionDeclarationCreateAttributes{
		AppDescription:                  "Uses TLS",
		ContainsProprietaryCryptography: false,
		ContainsThirdPartyCryptography:  true,
		AvailableOnFrenchStore:          true,
	}
	if _, err := client.CreateAppEncryptionDeclaration(context.Background(), "app-1", attrs); err != nil {
		t.Fatalf("CreateAppEncryptionDeclaration() error: %v", err)
	}
}

func TestSetBuildAppEncryptionDeclaration(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, "")
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/build-1/relationships/appEncryptionDeclaration" {
			t.Fatalf("expected path /v1/builds/build-1/relationships/appEncryptionDeclaration, got %s", req.URL.Path)
		}
		var payload Relationship
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppEncryptionDeclarations || payload.Data.ID != "decl-1" {
			t.Fatalf("unexpected relationship data: %+v", payload.Data)
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.SetBuildAppEncryptionDeclaration(context.Background(), "build-1", "decl-1"); err != nil {
		t.Fatalf("SetBuildAppEncryptionDeclaration() error: %v", err)
	}
}

func TestCreateAppEncryptionDeclarationDocument(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appEncryptionDeclarationDocuments","id":"doc-1","attributes":{"fileName":"export.pdf","fileSize":123}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appEncryptionDeclarationDocuments" {
			t.Fatalf("expected path /v1/appEncryptionDeclarationDocuments, got %s", req.URL.Path)
		}
		var payload AppEncryptionDeclarationDocumentCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppEncryptionDeclarationDocuments {
			t.Fatalf("expected type appEncryptionDeclarationDocuments, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.FileName != "export.pdf" || payload.Data.Attributes.FileSize != 123 {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.AppEncryptionDeclaration == nil {
			t.Fatalf("expected declaration relationship")
		}
		if payload.Data.Relationships.AppEncryptionDeclaration.Data.Type != ResourceTypeAppEncryptionDeclarations {
			t.Fatalf("expected relationship type appEncryptionDeclarations, got %q", payload.Data.Relationships.AppEncryptionDeclaration.Data.Type)
		}
		if payload.Data.Relationships.AppEncryptionDeclaration.Data.ID != "decl-1" {
			t.Fatalf("expected relationship id decl-1, got %q", payload.Data.Relationships.AppEncryptionDeclaration.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateAppEncryptionDeclarationDocument(context.Background(), "decl-1", "export.pdf", 123); err != nil {
		t.Fatalf("CreateAppEncryptionDeclarationDocument() error: %v", err)
	}
}

func TestUpdateAppEncryptionDeclarationDocument(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appEncryptionDeclarationDocuments","id":"doc-1","attributes":{"uploaded":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appEncryptionDeclarationDocuments/doc-1" {
			t.Fatalf("expected path /v1/appEncryptionDeclarationDocuments/doc-1, got %s", req.URL.Path)
		}
		var payload AppEncryptionDeclarationDocumentUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppEncryptionDeclarationDocuments || payload.Data.ID != "doc-1" {
			t.Fatalf("unexpected payload: %+v", payload.Data)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.Uploaded == nil || !*payload.Data.Attributes.Uploaded {
			t.Fatalf("expected uploaded true, got %+v", payload.Data.Attributes)
		}
		if payload.Data.Attributes.SourceFileChecksum == nil || *payload.Data.Attributes.SourceFileChecksum != "abcd1234" {
			t.Fatalf("expected checksum abcd1234, got %+v", payload.Data.Attributes.SourceFileChecksum)
		}
		assertAuthorized(t, req)
	}, response)

	uploaded := true
	checksum := "abcd1234"
	attrs := AppEncryptionDeclarationDocumentUpdateAttributes{
		SourceFileChecksum: &checksum,
		Uploaded:           &uploaded,
	}
	if _, err := client.UpdateAppEncryptionDeclarationDocument(context.Background(), "doc-1", attrs); err != nil {
		t.Fatalf("UpdateAppEncryptionDeclarationDocument() error: %v", err)
	}
}

func TestCreateAppStoreReviewDetail(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"contactEmail":"dev@example.com"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreReviewDetails" {
			t.Fatalf("expected path /v1/appStoreReviewDetails, got %s", req.URL.Path)
		}
		var payload AppStoreReviewDetailCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppStoreReviewDetails {
			t.Fatalf("expected type appStoreReviewDetails, got %q", payload.Data.Type)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.AppStoreVersion == nil {
			t.Fatalf("expected app store version relationship")
		}
		if payload.Data.Relationships.AppStoreVersion.Data.Type != ResourceTypeAppStoreVersions {
			t.Fatalf("expected relationship type appStoreVersions, got %q", payload.Data.Relationships.AppStoreVersion.Data.Type)
		}
		if payload.Data.Relationships.AppStoreVersion.Data.ID != "version-1" {
			t.Fatalf("expected relationship id version-1, got %q", payload.Data.Relationships.AppStoreVersion.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.ContactEmail == nil || *payload.Data.Attributes.ContactEmail != "dev@example.com" {
			t.Fatalf("expected contactEmail dev@example.com, got %+v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	contactEmail := "dev@example.com"
	attrs := &AppStoreReviewDetailCreateAttributes{
		ContactEmail: &contactEmail,
	}
	if _, err := client.CreateAppStoreReviewDetail(context.Background(), "version-1", attrs); err != nil {
		t.Fatalf("CreateAppStoreReviewDetail() error: %v", err)
	}
}

func TestUpdateAppStoreReviewDetail(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"contactPhone":"123"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreReviewDetails/detail-1" {
			t.Fatalf("expected path /v1/appStoreReviewDetails/detail-1, got %s", req.URL.Path)
		}
		var payload AppStoreReviewDetailUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppStoreReviewDetails || payload.Data.ID != "detail-1" {
			t.Fatalf("unexpected payload: %+v", payload.Data)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.ContactPhone == nil || *payload.Data.Attributes.ContactPhone != "123" {
			t.Fatalf("expected contactPhone 123, got %+v", payload.Data.Attributes)
		}
		assertAuthorized(t, req)
	}, response)

	contactPhone := "123"
	attrs := AppStoreReviewDetailUpdateAttributes{ContactPhone: &contactPhone}
	if _, err := client.UpdateAppStoreReviewDetail(context.Background(), "detail-1", attrs); err != nil {
		t.Fatalf("UpdateAppStoreReviewDetail() error: %v", err)
	}
}

func TestGetPerfPowerMetricsForApp(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"version":"1","productData":[]}`)
	client := newTestClient(t, func(req *http.Request) {
		assertAuthorized(t, req)
		if req.URL.Path != "/v1/apps/app-1/perfPowerMetrics" {
			t.Fatalf("expected path /v1/apps/app-1/perfPowerMetrics, got %s", req.URL.Path)
		}
		if req.Header.Get("Accept") != perfPowerMetricsAcceptHeader {
			t.Fatalf("expected Accept %q, got %q", perfPowerMetricsAcceptHeader, req.Header.Get("Accept"))
		}
		query := req.URL.Query()
		if query.Get("filter[platform]") != "IOS" {
			t.Fatalf("expected platform filter IOS, got %q", query.Get("filter[platform]"))
		}
		if query.Get("filter[metricType]") != "DISK,HANG" {
			t.Fatalf("expected metricType filter, got %q", query.Get("filter[metricType]"))
		}
		if query.Get("filter[deviceType]") != "iPhone15,2" {
			t.Fatalf("expected deviceType filter, got %q", query.Get("filter[deviceType]"))
		}
	}, response)

	_, err := client.GetPerfPowerMetricsForApp(
		context.Background(),
		"app-1",
		WithPerfPowerMetricsPlatforms([]string{"IOS"}),
		WithPerfPowerMetricsMetricTypes([]string{"DISK", "HANG"}),
		WithPerfPowerMetricsDeviceTypes([]string{"iPhone15,2"}),
	)
	if err != nil {
		t.Fatalf("GetPerfPowerMetricsForApp() error: %v", err)
	}
}

func TestGetDiagnosticSignatureLogs(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"version":"1","productData":[]}`)
	client := newTestClient(t, func(req *http.Request) {
		assertAuthorized(t, req)
		if req.URL.Path != "/v1/diagnosticSignatures/diag-1/logs" {
			t.Fatalf("expected path /v1/diagnosticSignatures/diag-1/logs, got %s", req.URL.Path)
		}
		if req.Header.Get("Accept") != diagnosticLogsAcceptHeader {
			t.Fatalf("expected Accept %q, got %q", diagnosticLogsAcceptHeader, req.Header.Get("Accept"))
		}
		query := req.URL.Query()
		if query.Get("limit") != "20" {
			t.Fatalf("expected limit 20, got %q", query.Get("limit"))
		}
	}, response)

	_, err := client.GetDiagnosticSignatureLogs(context.Background(), "diag-1", Limit[DiagnosticLogsOption](20))
	if err != nil {
		t.Fatalf("GetDiagnosticSignatureLogs() error: %v", err)
	}
}

func TestCreateAndroidToIosAppMappingDetail(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"androidToIosAppMappingDetails","id":"map-1"},"links":{"self":"https://example.com"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/androidToIosAppMappingDetails" {
			t.Fatalf("expected path /v1/androidToIosAppMappingDetails, got %s", req.URL.Path)
		}
		var payload AndroidToIosAppMappingDetailCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAndroidToIosAppMappingDetails {
			t.Fatalf("unexpected type: %s", payload.Data.Type)
		}
		if payload.Data.Attributes.PackageName != "com.example.android" {
			t.Fatalf("unexpected packageName: %s", payload.Data.Attributes.PackageName)
		}
		if len(payload.Data.Attributes.AppSigningKeyPublicCertificateSHA256Fingerprints) != 2 {
			t.Fatalf("expected 2 fingerprints, got %d", len(payload.Data.Attributes.AppSigningKeyPublicCertificateSHA256Fingerprints))
		}
		if payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("unexpected app relationship: %+v", payload.Data.Relationships.App)
		}
		assertAuthorized(t, req)
	}, response)

	_, err := client.CreateAndroidToIosAppMappingDetail(context.Background(), "app-1", AndroidToIosAppMappingDetailCreateAttributes{
		PackageName: "com.example.android",
		AppSigningKeyPublicCertificateSHA256Fingerprints: []string{"sha1", "sha2"},
	})
	if err != nil {
		t.Fatalf("CreateAndroidToIosAppMappingDetail() error: %v", err)
	}
}

func TestUpdateAndroidToIosAppMappingDetail(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"androidToIosAppMappingDetails","id":"map-1"},"links":{"self":"https://example.com"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/androidToIosAppMappingDetails/map-1" {
			t.Fatalf("expected path /v1/androidToIosAppMappingDetails/map-1, got %s", req.URL.Path)
		}
		var payload AndroidToIosAppMappingDetailUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAndroidToIosAppMappingDetails || payload.Data.ID != "map-1" {
			t.Fatalf("unexpected payload: %+v", payload.Data)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.PackageName == nil || payload.Data.Attributes.PackageName.Value == nil {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if *payload.Data.Attributes.PackageName.Value != "com.example.android.new" {
			t.Fatalf("unexpected packageName: %s", *payload.Data.Attributes.PackageName.Value)
		}
		assertAuthorized(t, req)
	}, response)

	packageValue := "com.example.android.new"
	_, err := client.UpdateAndroidToIosAppMappingDetail(context.Background(), "map-1", AndroidToIosAppMappingDetailUpdateAttributes{
		PackageName: &NullableString{Value: &packageValue},
	})
	if err != nil {
		t.Fatalf("UpdateAndroidToIosAppMappingDetail() error: %v", err)
	}
}
