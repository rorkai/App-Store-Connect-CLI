package cmdtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestIAPReviewScreenshotsCreatePrintsVerifiedScreenshot(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	imagePath := filepath.Join(t.TempDir(), "review.png")
	writeReviewScreenshotPNG(t, imagePath)
	imageInfo, err := os.Stat(imagePath)
	if err != nil {
		t.Fatalf("stat review screenshot fixture: %v", err)
	}

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	getRequests := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots":
			body := fmt.Sprintf(`{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png","fileSize":%d,"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/upload/shot-1","length":%d,"offset":0}]}}}`, imageInfo.Size(), imageInfo.Size())
			return jsonResponse(http.StatusCreated, body)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1":
			getRequests++
			return jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png","assetDeliveryState":{"state":"COMPLETE"}}}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "review-screenshots", "create",
			"--iap-id", "9000000001",
			"--file", imagePath,
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr != nil {
		t.Fatalf("expected success, got %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if getRequests != 1 {
		t.Fatalf("expected 1 GET request from polling, got %d", getRequests)
	}

	var output struct {
		Data struct {
			Attributes struct {
				AssetDeliveryState struct {
					State string `json:"state"`
				} `json:"assetDeliveryState"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
	}
	if output.Data.Attributes.AssetDeliveryState.State != "COMPLETE" {
		t.Fatalf("expected output assetDeliveryState COMPLETE, got %q", output.Data.Attributes.AssetDeliveryState.State)
	}
}

func TestIAPReviewScreenshotsCreateFailsWhenDeliveryVerificationFails(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	imagePath := filepath.Join(t.TempDir(), "review.png")
	writeReviewScreenshotPNG(t, imagePath)
	imageInfo, err := os.Stat(imagePath)
	if err != nil {
		t.Fatalf("stat review screenshot fixture: %v", err)
	}

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	getRequests := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots":
			body := fmt.Sprintf(`{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png","fileSize":%d,"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/upload/shot-1","length":%d,"offset":0}]}}}`, imageInfo.Size(), imageInfo.Size())
			return jsonResponse(http.StatusCreated, body)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1":
			getRequests++
			return jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png","assetDeliveryState":{"state":"FAILED","errors":[{"code":"STATE_ERROR"}]}}}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "review-screenshots", "create",
			"--iap-id", "9000000001",
			"--file", imagePath,
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected delivery verification failure to return an error")
	}
	if !strings.Contains(runErr.Error(), "delivery failed") || !strings.Contains(runErr.Error(), "STATE_ERROR") {
		t.Fatalf("expected delivery failure details in error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on verification failure, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if getRequests != 1 {
		t.Fatalf("expected 1 GET request from polling, got %d", getRequests)
	}
}

func TestIAPReviewScreenshotsCreateRejectsNumericIDAfterLookupTimeout(t *testing.T) {
	setupStableSelectorAuth(t)
	t.Setenv("ASC_APP_ID", "")
	lookupTimeout := expireSelectorLookup(t)

	imagePath := filepath.Join(t.TempDir(), "review.png")
	writeReviewScreenshotPNG(t, imagePath)

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requests := 0
	getRequests := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123/inAppPurchasesV2":
			return lookupTimeout(req)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"iap", "review-screenshots", "create",
			"--app", "123",
			"--iap-id", "2024",
			"--file", imagePath,
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil || !strings.Contains(runErr.Error(), "resolve in-app purchase by product ID") {
		t.Fatalf("expected lookup timeout before screenshot upload, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requests != 1 {
		t.Fatalf("expected lookup timeout with no screenshot upload, got %d requests", requests)
	}
	if getRequests != 0 {
		t.Fatalf("expected no polling after lookup timeout, got %d GET requests", getRequests)
	}
}

func TestIAPReviewScreenshotsCreateConflictDiagnostics(t *testing.T) {
	const conflictBody = `{"errors":[{"status":"409","code":"ENTITY_ERROR.MEDIA_ASSET_CREATION_NOT_ALLOWED","title":"Resource Creation Not Allowed","detail":"An in-app purchase can only have one review screenshot."}]}`

	tests := []struct {
		name     string
		readback []conflictLookup
		want     []string
		withFile bool
	}{
		{
			name:     "existing_screenshot",
			withFile: true,
			readback: []conflictLookup{
				{
					request: asctest.GET("/v2/inAppPurchases/9000000001/appStoreReviewScreenshot"),
					body:    `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"existing-shot-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`,
				},
			},
			want: []string{
				"existing-shot-1",
				"COMPLETE",
				"asc iap review-screenshots view --iap-id 9000000001",
				"asc iap review-screenshots delete --screenshot-id existing-shot-1 --confirm",
				"asc iap review-screenshots create --iap-id 9000000001 --file ",
			},
		},
		{
			name: "iap_state_disallows_creation",
			readback: []conflictLookup{
				{
					request: asctest.GET("/v2/inAppPurchases/9000000001"),
					body:    `{"data":{"type":"inAppPurchases","id":"9000000001","attributes":{"name":"Pro","productId":"com.example.pro","inAppPurchaseType":"NON_CONSUMABLE","state":"WAITING_FOR_REVIEW"}}}`,
				},
			},
			want: []string{
				"WAITING_FOR_REVIEW",
				"asc iap view --iap-id 9000000001",
			},
		},
		{
			name: "readback_unavailable_fallback",
			want: []string{
				"asc iap review-screenshots view --iap-id IAP_ID",
				"asc iap review-screenshots delete --screenshot-id SCREENSHOT_ID --confirm",
				"asc iap view --iap-id IAP_ID",
			},
		},
	}

	placeholderWant := tests[len(tests)-1].want

	for _, test := range tests {
		for _, mode := range []string{"text", "json"} {
			t.Run(test.name+"/"+mode, func(t *testing.T) {
				t.Setenv("ASC_APP_ID", "")
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

				filePath := filepath.Join(t.TempDir(), "review.png")
				writeReviewScreenshotPNG(t, filePath)
				quotedPath, ok := shared.ShellQuote(filePath)
				if !ok {
					t.Fatalf("fixture path %q is not shell-quotable", filePath)
				}

				reg := asctest.NewRegistry(t)
				reg.Register(asctest.POST("/v1/inAppPurchaseAppStoreReviewScreenshots"), asctest.JSON(http.StatusConflict, conflictBody))
				switch test.name {
				case "existing_screenshot":
					reg.Register(test.readback[0].request, asctest.JSON(http.StatusOK, test.readback[0].body))
				case "iap_state_disallows_creation":
					reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/appStoreReviewScreenshot"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"No screenshot."}]}`))
					reg.Register(test.readback[0].request, asctest.JSON(http.StatusOK, test.readback[0].body))
				case "readback_unavailable_fallback":
					reg.Register(asctest.GET("/v2/inAppPurchases/9000000001/appStoreReviewScreenshot"), asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Server Error","detail":"Temporary outage"}]}`))
				}

				args := []string{}
				if mode == "json" {
					args = append(args, "--error-format", "json")
				}
				args = append(args, "iap", "review-screenshots", "create", "--iap-id", "9000000001", "--file", filePath)

				stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
				if code != cmd.ExitConflict {
					t.Fatalf("exit code = %d, want %d (stderr=%q)", code, cmd.ExitConflict, stderr)
				}
				if stdout != "" {
					t.Fatalf("stdout = %q, want empty", stdout)
				}
				got, want := stderr, test.want
				if mode == "json" {
					var envelope struct {
						Error struct {
							Type       string `json:"type"`
							ExitCode   int    `json:"exit_code"`
							HTTPStatus int    `json:"http_status"`
							Hint       string `json:"hint"`
						} `json:"error"`
					}
					if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
						t.Fatalf("decode JSON stderr %q: %v", stderr, err)
					}
					if envelope.Error.Type != "resource_conflict" || envelope.Error.HTTPStatus != http.StatusConflict || envelope.Error.ExitCode != cmd.ExitConflict {
						t.Fatalf("unexpected JSON error %+v", envelope.Error)
					}
					got = envelope.Error.Hint
					want = placeholderWant
					for _, private := range []string{"existing-shot-1", "9000000001", filePath, "WAITING_FOR_REVIEW"} {
						if strings.Contains(stderr, private) {
							t.Fatalf("JSON stderr = %q, exposes %q", stderr, private)
						}
					}
				} else if !strings.Contains(got, "Hint:") {
					t.Fatalf("text stderr = %q, missing Hint:", got)
				}
				for _, want := range want {
					if !strings.Contains(got, want) {
						t.Fatalf("guidance = %q, missing %q", got, want)
					}
				}
				if mode == "text" && test.withFile && !strings.Contains(got, "asc iap review-screenshots create --iap-id 9000000001 --file "+quotedPath) {
					t.Fatalf("guidance = %q, missing quoted create command with %s", got, quotedPath)
				}
			})
		}
	}
}
