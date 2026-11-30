package productpages

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestExecuteExperimentTreatmentLocalizationScreenshotUpload_UploadCreatesSetAndOrdersUploads(t *testing.T) {
	dir := t.TempDir()
	fileA := writeCustomPageTestPNG(t, dir, "01-home.png")
	fileB := writeCustomPageTestPNG(t, dir, "02-settings.png")
	sizes := map[string]int64{
		"new-1": customPageFileSize(t, fileA),
		"new-2": customPageFileSize(t, fileB),
	}

	createdSet := false
	relationshipPatchCalled := false
	origTransport := http.DefaultTransport
	http.DefaultTransport = customPageUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionExperimentTreatmentLocalizations/tloc-1/appScreenshotSets":
			return customPageJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshotSets":
			createdSet = true
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read create screenshot-set body: %v", err)
			}
			if !strings.Contains(string(body), "appStoreVersionExperimentTreatmentLocalization") {
				t.Fatalf("expected PPO treatment-localization relationship in body, got %s", string(body))
			}
			return customPageJSONResponse(http.StatusCreated, `{"data":{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read create screenshot body: %v", err)
			}
			id := "new-1"
			if strings.Contains(string(body), "02-settings.png") {
				id = "new-2"
			}
			return customPageJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/%s","length":%d,"offset":0}]}}}`, id, id, sizes[id]))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return customPageJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return customPageJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"uploaded":true}}}`, id))
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return customPageJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"sourceFileChecksum":"settled"}}}`, id))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read relationship patch body: %v", err)
			}
			var payload asc.RelationshipRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode relationship patch body: %v", err)
			}
			gotIDs := make([]string, 0, len(payload.Data))
			for _, item := range payload.Data {
				gotIDs = append(gotIDs, item.ID)
			}
			wantIDs := []string{"new-1", "new-2"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Fatalf("relationship order = %v, want %v", gotIDs, wantIDs)
			}
			relationshipPatchCalled = true
			return customPageJSONResponse(http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newCustomPageTestClientWithTimeout(t, 0)
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }

	result, err := executeExperimentTreatmentLocalizationScreenshotUpload(context.Background(), d, "tloc-1", dir, "IPHONE_65", false, false)
	if err != nil {
		t.Fatalf("executeExperimentTreatmentLocalizationScreenshotUpload() error: %v", err)
	}
	if result.SetID != "set-1" {
		t.Fatalf("expected set ID set-1, got %q", result.SetID)
	}
	if len(result.Results) != 2 {
		t.Fatalf("expected 2 uploaded screenshots, got %d", len(result.Results))
	}
	if !createdSet {
		t.Fatal("expected missing screenshot set to be created")
	}
	if !relationshipPatchCalled {
		t.Fatal("expected screenshot relationship reorder PATCH to be called")
	}
}

func TestExecuteExperimentTreatmentLocalizationScreenshotUpload_CanonicalizesAliasDisplayTypeForAPI(t *testing.T) {
	dir := t.TempDir()
	file := writeDisplayTypeTestPNG(t, dir, "01-home.png", "APP_IPHONE_69")
	fileSize := customPageFileSize(t, file)

	createdSetDisplayType := ""
	origTransport := http.DefaultTransport
	http.DefaultTransport = customPageUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionExperimentTreatmentLocalizations/tloc-1/appScreenshotSets":
			return customPageJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshotSets":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read create screenshot-set body: %v", err)
			}
			var payload asc.AppScreenshotSetCreateRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode create screenshot-set body: %v", err)
			}
			createdSetDisplayType = payload.Data.Attributes.ScreenshotDisplayType
			return customPageJSONResponse(http.StatusCreated, `{"data":{"type":"appScreenshotSets","id":"set-69","attributes":{"screenshotDisplayType":"APP_IPHONE_67"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-69/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-69/relationships/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			return customPageJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-1","length":%d,"offset":0}]}}}`, fileSize))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return customPageJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
			return customPageJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
			return customPageJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"sourceFileChecksum":"settled"}}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-69/relationships/appScreenshots":
			return customPageJSONResponse(http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newCustomPageTestClient(t)
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }

	result, err := executeExperimentTreatmentLocalizationScreenshotUpload(context.Background(), d, "tloc-1", dir, "IPHONE_69", false, false)
	if err != nil {
		t.Fatalf("executeExperimentTreatmentLocalizationScreenshotUpload() error: %v", err)
	}
	if createdSetDisplayType != "APP_IPHONE_67" {
		t.Fatalf("expected canonical create display type APP_IPHONE_67, got %q", createdSetDisplayType)
	}
	if result.DisplayType != "APP_IPHONE_67" {
		t.Fatalf("expected canonical result display type APP_IPHONE_67, got %q", result.DisplayType)
	}
}

func TestExecuteExperimentTreatmentLocalizationScreenshotUpload_UploadPreservesExistingOrderAndAppendsNewUploads(t *testing.T) {
	dir := t.TempDir()
	fileA := writeCustomPageTestPNG(t, dir, "01-home.png")
	fileB := writeCustomPageTestPNG(t, dir, "02-settings.png")
	sizes := map[string]int64{
		"new-1": customPageFileSize(t, fileA),
		"new-2": customPageFileSize(t, fileB),
	}

	relationshipPatchCalled := false
	origTransport := http.DefaultTransport
	http.DefaultTransport = customPageUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionExperimentTreatmentLocalizations/tloc-1/appScreenshotSets":
			return customPageJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1"},{"type":"appScreenshots","id":"old-2"}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1"},{"type":"appScreenshots","id":"old-2"}]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read create screenshot body: %v", err)
			}
			id := "new-1"
			if strings.Contains(string(body), "02-settings.png") {
				id = "new-2"
			}
			return customPageJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/%s","length":%d,"offset":0}]}}}`, id, id, sizes[id]))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return customPageJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return customPageJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"uploaded":true}}}`, id))
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return customPageJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"sourceFileChecksum":"settled"}}}`, id))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read relationship patch body: %v", err)
			}
			var payload asc.RelationshipRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode relationship patch body: %v", err)
			}
			gotIDs := make([]string, 0, len(payload.Data))
			for _, item := range payload.Data {
				gotIDs = append(gotIDs, item.ID)
			}
			wantIDs := []string{"old-1", "old-2", "new-1", "new-2"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Fatalf("relationship order = %v, want %v", gotIDs, wantIDs)
			}
			relationshipPatchCalled = true
			return customPageJSONResponse(http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newCustomPageTestClient(t)
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }

	result, err := executeExperimentTreatmentLocalizationScreenshotUpload(context.Background(), d, "tloc-1", dir, "IPHONE_65", false, false)
	if err != nil {
		t.Fatalf("executeExperimentTreatmentLocalizationScreenshotUpload() error: %v", err)
	}
	if result.SetID != "set-1" {
		t.Fatalf("expected set ID set-1, got %q", result.SetID)
	}
	if len(result.Results) != 2 {
		t.Fatalf("expected 2 uploaded screenshots, got %d", len(result.Results))
	}
	if !relationshipPatchCalled {
		t.Fatal("expected screenshot relationship reorder PATCH to be called")
	}
}

func TestExecuteExperimentTreatmentLocalizationScreenshotUpload_SyncDeletesExistingScreenshotsAndReordersUploads(t *testing.T) {
	dir := t.TempDir()
	fileA := writeCustomPageTestPNG(t, dir, "01-home.png")
	fileB := writeCustomPageTestPNG(t, dir, "02-settings.png")
	sizes := map[string]int64{
		"new-1": customPageFileSize(t, fileA),
		"new-2": customPageFileSize(t, fileB),
	}

	deletedExisting := false
	relationshipPatchCalled := false
	origTransport := http.DefaultTransport
	http.DefaultTransport = customPageUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionExperimentTreatmentLocalizations/tloc-1/appScreenshotSets":
			return customPageJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshots","id":"old-1","attributes":{"fileName":"legacy.png"}}]}`)
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/appScreenshots/old-1":
			deletedExisting = true
			return customPageJSONResponse(http.StatusNoContent, "")
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read create screenshot body: %v", err)
			}
			id := "new-1"
			if strings.Contains(string(body), "02-settings.png") {
				id = "new-2"
			}
			return customPageJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/%s","length":%d,"offset":0}]}}}`, id, id, sizes[id]))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return customPageJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return customPageJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"uploaded":true}}}`, id))
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return customPageJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"%s","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"sourceFileChecksum":"settled"}}}`, id))
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read relationship patch body: %v", err)
			}
			var payload asc.RelationshipRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode relationship patch body: %v", err)
			}
			gotIDs := make([]string, 0, len(payload.Data))
			for _, item := range payload.Data {
				gotIDs = append(gotIDs, item.ID)
			}
			wantIDs := []string{"new-1", "new-2"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Fatalf("relationship order = %v, want %v", gotIDs, wantIDs)
			}
			relationshipPatchCalled = true
			return customPageJSONResponse(http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newCustomPageTestClient(t)
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }

	result, err := executeExperimentTreatmentLocalizationScreenshotUpload(context.Background(), d, "tloc-1", dir, "IPHONE_65", true, true)
	if err != nil {
		t.Fatalf("executeExperimentTreatmentLocalizationScreenshotUpload() error: %v", err)
	}
	if result.SetID != "set-1" {
		t.Fatalf("expected set ID set-1, got %q", result.SetID)
	}
	if len(result.Results) != 2 {
		t.Fatalf("expected 2 uploaded screenshots, got %d", len(result.Results))
	}
	if !deletedExisting {
		t.Fatal("expected sync to delete existing screenshots before upload")
	}
	if !relationshipPatchCalled {
		t.Fatal("expected screenshot relationship reorder PATCH to be called")
	}
}

func TestExecuteExperimentTreatmentLocalizationScreenshotUpload_UsesRequestTimeoutForMetadataCalls(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "1s")
	t.Setenv("ASC_UPLOAD_TIMEOUT", "10m")

	dir := t.TempDir()
	file := writeCustomPageTestPNG(t, dir, "01-home.png")
	fileSize := customPageFileSize(t, file)

	var metadataRemaining time.Duration

	origTransport := http.DefaultTransport
	http.DefaultTransport = customPageUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if !ok {
			t.Fatalf("expected request deadline for %s %s", req.Method, req.URL.Path)
		}

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionExperimentTreatmentLocalizations/tloc-1/appScreenshotSets":
			metadataRemaining = time.Until(deadline)
			return customPageJSONResponse(http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return customPageJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			return customPageJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-1","length":%d,"offset":0}]}}}`, fileSize))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return customPageJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshots/new-1":
			return customPageJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshots/new-1":
			return customPageJSONResponse(http.StatusOK, `{"data":{"type":"appScreenshots","id":"new-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"},"sourceFileChecksum":"settled"}}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appScreenshotSets/set-1/relationships/appScreenshots":
			return customPageJSONResponse(http.StatusNoContent, "")
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
	t.Cleanup(func() {
		http.DefaultTransport = origTransport
	})

	client := newCustomPageTestClient(t)
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }

	if _, err := executeExperimentTreatmentLocalizationScreenshotUpload(context.Background(), d, "tloc-1", dir, "IPHONE_65", false, false); err != nil {
		t.Fatalf("executeExperimentTreatmentLocalizationScreenshotUpload() error: %v", err)
	}

	if metadataRemaining <= 0 || metadataRemaining > 5*time.Second {
		t.Fatalf("expected metadata request timeout near ASC_TIMEOUT, got %s remaining", metadataRemaining)
	}
}

func TestProductPageScreenshotWriteFailureKeepsReceipt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		command   func(*shared.Deps) *ffcli.Command
		ownerPath string
		lookup    string
		replace   bool
	}{
		{"treatment sync", newExperimentTreatmentLocalizationScreenshotSetsSyncCommand, "/v1/appStoreVersionExperimentTreatmentLocalizations/fixture-localization/appScreenshotSets", treatmentScreenshotSetsListCommand, true},
		{"custom page upload", newCustomPageLocalizationsScreenshotSetsUploadCommand, "/v1/appCustomProductPageLocalizations/fixture-localization/appScreenshotSets", customPageScreenshotSetsListCommand, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "0")
			dir := t.TempDir()
			writeCustomPageTestPNG(t, dir, "fixture-file.png")
			var mutations []string
			transport := customPageUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == tc.ownerPath:
					return customPageJSONResponse(200, `{"data":[{"type":"appScreenshotSets","id":"fixture-set","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/fixture-set/appScreenshots":
					return customPageJSONResponse(200, `{"data":[{"type":"appScreenshots","id":"fixture-old","attributes":{"fileName":"fixture-old.png"}}]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/fixture-set/relationships/appScreenshots":
					return customPageJSONResponse(200, `{"data":[{"type":"appScreenshots","id":"fixture-old"}]}`)
				case req.Method == http.MethodDelete && req.URL.Path == "/v1/appScreenshots/fixture-old":
					mutations = append(mutations, "delete")
					return customPageJSONResponse(204, "")
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
					mutations = append(mutations, "upload")
					return customPageJSONResponse(503, `{"errors":[{"status":"503","detail":"fixture-provider-failure"}]}`)
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			})
			client := newCustomPageTestClientWithHTTPClient(t, &http.Client{Transport: transport})
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			cmd := tc.command(d)
			opts := []string{"--localization-id", "fixture-localization", "--path", dir, "--device-type", "IPHONE_65", "--output", "json"}
			if tc.replace {
				opts = append(opts, "--confirm")
			}
			if err := cmd.Parse(opts); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if err == nil {
				t.Fatal("expected failed upload")
			}
			want := []string{"upload"}
			if tc.replace {
				want = []string{"delete", "upload"}
			}
			if !reflect.DeepEqual(mutations, want) {
				t.Fatalf("mutations = %v, want %v", mutations, want)
			}
			var receipt struct {
				SetID   string                      `json:"setId"`
				Results []asc.AssetUploadResultItem `json:"results"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil || receipt.SetID != "fixture-set" {
				t.Fatalf("missing partial receipt: %q (%v)", stdout.String(), err)
			}
			if tc.replace && (len(receipt.Results) == 0 || receipt.Results[0].AssetID != "fixture-old" || receipt.Results[0].State != "deleted") {
				t.Fatalf("receipt loses the acknowledged deletion: %+v", receipt)
			}
			hint := shared.JSONRecoveryHint(err)
			if !strings.Contains(hint, tc.lookup) || !strings.Contains(hint, "before retrying") || strings.Contains(hint, "fixture-") {
				t.Fatalf("missing owner-scoped recovery: %q", hint)
			}
		})
	}
}
