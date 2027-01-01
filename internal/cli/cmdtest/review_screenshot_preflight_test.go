package cmdtest

import (
	"bytes"
	"cmp"
	"crypto/md5"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

var (
	reviewScreenshotPNGOnce  sync.Once
	reviewScreenshotPNGBytes []byte
)

// reviewScreenshotPNG returns an opaque PNG at an accepted App Review
// screenshot size (iPhone 3.5-inch without status bar), encoded once.
func reviewScreenshotPNG(t *testing.T) []byte {
	t.Helper()
	reviewScreenshotPNGOnce.Do(func() {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 640, 920))); err != nil {
			panic(fmt.Sprintf("encode review screenshot fixture: %v", err))
		}
		reviewScreenshotPNGBytes = buf.Bytes()
	})
	return append([]byte(nil), reviewScreenshotPNGBytes...)
}

// writeReviewScreenshotPNG writes an opaque PNG that passes the local review
// screenshot preflight.
func writeReviewScreenshotPNG(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, reviewScreenshotPNG(t), 0o600); err != nil {
		t.Fatalf("write review screenshot fixture: %v", err)
	}
}

func writeOpaquePNG(t *testing.T, path string, width, height int) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
}

// failOnAnyRequest installs a registry with no stubs that records any App
// Store Connect request, proving the preflight rejected the file before
// contacting it.
func failOnAnyRequest(t *testing.T) *asctest.Registry {
	t.Helper()
	reg := asctest.NewRegistry(t)
	reg.Install()
	return reg
}

func writeJPEGNamed(t *testing.T, path string, width, height int) {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write jpeg: %v", err)
	}
}

// assertReviewScreenshotRejectedBeforeRequest runs args through the root
// entrypoint and asserts the review screenshot was rejected as a usage error
// (exit 2) with exactly the one diagnostic line wantError, without the
// command's usage page, and before any App Store Connect request.
func assertReviewScreenshotRejectedBeforeRequest(t *testing.T, args []string, requests *asctest.Registry, wantError string) {
	t.Helper()
	code := -1
	stdout, stderr := captureOutput(t, func() {
		code = rootcmd.Run(args, "1.2.3")
	})
	if code != rootcmd.ExitUsage {
		t.Fatalf("exit code = %d, want %d (usage); stderr = %q", code, rootcmd.ExitUsage, stderr)
	}
	if got := len(requests.Requests()); got != 0 {
		t.Fatalf("expected no App Store Connect requests, got %d", got)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if want := "Error: " + wantError + "\n"; stderr != want {
		t.Fatalf("stderr = %q, want exactly %q", stderr, want)
	}
}

func TestReviewScreenshotUploadsRejectFormatProblemsBeforeAnyRequest(t *testing.T) {
	commands := []struct {
		name   string
		args   func(path string) []string
		prefix string
	}{
		{
			name: "subscriptions review screenshots create",
			args: func(path string) []string {
				return []string{"subscriptions", "review", "screenshots", "create", "--subscription-id", "8000000001", "--file", path}
			},
			prefix: "subscriptions review screenshots create: ",
		},
		{
			name: "iap review-screenshots create",
			args: func(path string) []string {
				return []string{"iap", "review-screenshots", "create", "--iap-id", "9000000001", "--file", path}
			},
			prefix: "iap review-screenshots create: ",
		},
		{
			name: "iap review-screenshots update",
			args: func(path string) []string {
				return []string{"iap", "review-screenshots", "update", "--screenshot-id", "shot-1", "--file", path}
			},
			prefix: "iap review-screenshots update: ",
		},
	}
	fixtures := []struct {
		name  string
		file  string
		write func(t *testing.T, path string)
		want  func(path string) string
	}{
		{
			name:  "JPEG data with .png extension",
			file:  "review.png",
			write: func(t *testing.T, path string) { writeJPEGNamed(t, path, 1290, 2796) },
			want: func(path string) string {
				return fmt.Sprintf("review screenshot %q is JPEG data but has a .png extension; rename it to review.jpg or re-export it as PNG", path)
			},
		},
		{
			name:  "GIF data with .png extension",
			file:  "review.png",
			write: writeGIF,
			want: func(path string) string {
				return fmt.Sprintf("review screenshot %q is GIF data; App Store Connect accepts PNG or JPEG screenshots (.png, .jpg, or .jpeg); re-export it as PNG or JPEG", path)
			},
		},
		{
			name:  "PNG data with .webp extension",
			file:  "review.webp",
			write: func(t *testing.T, path string) { writeReviewScreenshotPNG(t, path) },
			want: func(path string) string {
				return fmt.Sprintf("review screenshot %q has a .webp extension; App Store Connect accepts only .png, .jpg, or .jpeg file names; rename it to review.png", path)
			},
		},
	}
	for _, command := range commands {
		for _, fixture := range fixtures {
			t.Run(command.name+"/"+fixture.name, func(t *testing.T) {
				setupAuth(t)
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
				requests := failOnAnyRequest(t)

				path := filepath.Join(t.TempDir(), fixture.file)
				fixture.write(t, path)

				assertReviewScreenshotRejectedBeforeRequest(t, command.args(path), requests, command.prefix+fixture.want(path))
			})
		}
	}
}

func TestSubscriptionsSetupRejectsMislabeledReviewScreenshotBeforeAnyRequest(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	requests := failOnAnyRequest(t)

	path := filepath.Join(t.TempDir(), "paywall.png")
	writeJPEGNamed(t, path, 1290, 2796)

	assertReviewScreenshotRejectedBeforeRequest(t, []string{
		"subscriptions", "setup",
		"--group-id", "GROUP_ID",
		"--reference-name", "Pro Monthly",
		"--product-id", "com.example.pro.monthly",
		"--review-screenshot", path,
	}, requests, fmt.Sprintf("invalid --review-screenshot: review screenshot %q is JPEG data but has a .png extension; rename it to paywall.jpg or re-export it as PNG", path))
}

func TestIAPImportRejectsNonPNGReviewScreenshotBeforeAnyRequest(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	requests := failOnAnyRequest(t)

	dir := t.TempDir()
	filePath := writeIAPImportFile(t, dir, `{"products":[{"type":"CONSUMABLE","referenceName":"Coins","productId":"com.example.coins","reviewScreenshot":"shots/coins.png"}]}`)
	writeGIF(t, writeIAPImportScreenshot(t, dir))

	assertReviewScreenshotRejectedBeforeRequest(
		t,
		[]string{"iap", "import", "--app", "123456789", "--file", filePath, "--confirm", "--output", "json"},
		requests,
		`iap import: products[0]: reviewScreenshot "shots/coins.png": review screenshot "shots/coins.png" is GIF data; App Store Connect accepts PNG or JPEG screenshots (.png, .jpg, or .jpeg); re-export it as PNG or JPEG`,
	)
}

// writeGIF writes GIF data, which App Store Connect does not accept as a
// review screenshot, to path whatever its extension.
func writeGIF(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	if err := gif.Encode(&buf, image.NewPaletted(image.Rect(0, 0, 640, 920), color.Palette{color.Black, color.White}), nil); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write gif: %v", err)
	}
}

// runIAPReviewScreenshotCreateWithMockUpload runs a successful create against
// a mocked reservation, upload, commit, and delivery check.
func runIAPReviewScreenshotCreateWithMockUpload(t *testing.T, path string) (string, bool) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat fixture: %v", err)
	}
	size := info.Size()

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	uploaded := false
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots":
			return jsonResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":%q,"fileSize":%d,"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/upload/shot-1","length":%d,"offset":0}]}}}`, filepath.Base(path), size, size))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			uploaded = true
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/inAppPurchaseAppStoreReviewScreenshots/shot-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	_, stderr, runErr := runRootCommand(t, []string{"iap", "review-screenshots", "create", "--iap-id", "9000000001", "--file", path, "--output", "json"})
	if runErr != nil {
		t.Fatalf("expected success, got %v", runErr)
	}
	return stderr, uploaded
}

func TestIAPReviewScreenshotsCreateWarnsAboutUndocumentedSizeAndUploads(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	path := filepath.Join(t.TempDir(), "paywall.png")
	writeOpaquePNG(t, path, 1179, 2560)

	stderr, uploaded := runIAPReviewScreenshotCreateWithMockUpload(t, path)
	if !uploaded {
		t.Fatal("expected the screenshot to upload despite the size warning")
	}
	want := fmt.Sprintf("Warning: review screenshot %q is 1179x2560 pixels, which matches no documented App Store screenshot size (nearest documented size: 1179x2556)", path)
	if strings.Count(stderr, want) != 1 {
		t.Fatalf("stderr %q does not contain %q exactly once", stderr, want)
	}
}

func TestSubscriptionsReviewScreenshotsCreateWarnsAboutUndocumentedSizeAndUploads(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	path := filepath.Join(t.TempDir(), "paywall.png")
	writeOpaquePNG(t, path, 1024, 1024)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat fixture: %v", err)
	}
	checksum := reviewScreenshotFileMD5(t, path)

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	uploaded := false
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/appStoreReviewScreenshot":
			return jsonResponse(http.StatusOK, `{"data":null}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionAppStoreReviewScreenshots":
			return jsonResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"paywall.png","fileSize":%d,"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/upload/shot-1","length":%d,"offset":0}]}}}`, info.Size(), info.Size()))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			uploaded = true
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/subscriptionAppStoreReviewScreenshots/shot-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"paywall.png"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAppStoreReviewScreenshots/shot-1":
			return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"paywall.png","sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, checksum))
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	_, stderr, runErr := runRootCommand(t, []string{"subscriptions", "review", "screenshots", "create", "--subscription-id", "8000000001", "--file", path, "--output", "json"})
	if runErr != nil {
		t.Fatalf("expected success, got %v", runErr)
	}
	if !uploaded {
		t.Fatal("expected the screenshot to upload despite the size warning")
	}
	want := fmt.Sprintf("Warning: review screenshot %q is 1024x1024 pixels, which matches no documented App Store screenshot size", path)
	if strings.Count(stderr, want) != 1 {
		t.Fatalf("stderr %q does not contain %q exactly once", stderr, want)
	}
}

func TestIAPReviewScreenshotsCreateWarnsAboutTruncatedImageAndUploads(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	path := filepath.Join(t.TempDir(), "review.png")
	data := reviewScreenshotPNG(t)
	if err := os.WriteFile(path, data[:len(data)/2], 0o600); err != nil {
		t.Fatalf("write truncated png: %v", err)
	}

	stderr, uploaded := runIAPReviewScreenshotCreateWithMockUpload(t, path)
	if !uploaded {
		t.Fatal("expected the screenshot to upload despite the decode warning")
	}
	want := fmt.Sprintf("Warning: review screenshot %q could not be fully decoded", path)
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr %q does not contain %q", stderr, want)
	}
}

func TestIAPReviewScreenshotsCreateWarnsAboutAlphaChannelAndUploads(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	path := filepath.Join(t.TempDir(), "review.png")
	img := image.NewNRGBA(image.Rect(0, 0, 640, 920))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 128})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}

	stderr, uploaded := runIAPReviewScreenshotCreateWithMockUpload(t, path)
	if !uploaded {
		t.Fatal("expected the screenshot to upload despite the warning")
	}
	want := fmt.Sprintf("Warning: review screenshot %q has an alpha channel", path)
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr %q does not contain %q", stderr, want)
	}
}

func TestIAPImportRechecksReviewScreenshotReplacedAfterPlanning(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	dir := t.TempDir()
	filePath := writeIAPImportFile(t, dir, `{"products":[{"type":"CONSUMABLE","referenceName":"Coins","productId":"com.example.coins","reviewScreenshot":"shots/coins.png"}]}`)
	screenshotPath := writeIAPImportScreenshot(t, dir)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/inAppPurchasesV2", "fields[inAppPurchases]=productId", "filter[productId]=com.example.coins", "limit=200"), func(req *http.Request) (*http.Response, error) {
		writeJPEGNamed(t, screenshotPath, 640, 920)
		return asctest.JSON(http.StatusOK, `{"data":[]}`)(req)
	})
	createdProduct := false
	reg.Register(asctest.POST("/v2/inAppPurchases").JSONBody(`{"data":{"type":"inAppPurchases","attributes":{"name":"Coins","productId":"com.example.coins","inAppPurchaseType":"CONSUMABLE"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`), func(req *http.Request) (*http.Response, error) {
		createdProduct = true
		return asctest.JSON(http.StatusCreated, `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{}}}`)(req)
	})

	_, stderr, err := runIAPImport(t, []string{"iap", "import", "--app", "123456789", "--file", filePath, "--confirm", "--output", "json"})
	if err == nil || !createdProduct {
		t.Fatalf("run error = %v, product created = %t, stderr = %q; want rejection after product creation", err, createdProduct, stderr)
	}
	if want := `review screenshot "shots/coins.png" is JPEG data but has a .png extension`; !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err.Error(), want)
	}
}

func TestIAPImportWarnsOnceAtUpload(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	dir := t.TempDir()
	filePath := writeIAPImportFile(t, dir, `{"products":[{"type":"CONSUMABLE","referenceName":"Coins","productId":"com.example.coins","reviewScreenshot":"shots/coins.png"}]}`)
	screenshotPath := writeIAPImportScreenshot(t, dir)
	img := image.NewNRGBA(image.Rect(0, 0, 1000, 1000))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 128})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(screenshotPath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/inAppPurchasesV2", "fields[inAppPurchases]=productId", "filter[productId]=com.example.coins", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.POST("/v2/inAppPurchases").JSONBody(`{"data":{"type":"inAppPurchases","attributes":{"name":"Coins","productId":"com.example.coins","inAppPurchaseType":"CONSUMABLE"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{}}}`))
	reserved := false
	reg.Register(asctest.POST("/v1/inAppPurchaseAppStoreReviewScreenshots").JSONBody(fmt.Sprintf(`{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","attributes":{"fileSize":%d,"fileName":"coins.png"},"relationships":{"inAppPurchaseV2":{"data":{"type":"inAppPurchases","id":"iap-1"}}}}}`, buf.Len())), func(req *http.Request) (*http.Response, error) {
		reserved = true
		return asctest.JSON(http.StatusCreated, `{"data":{"type":"inAppPurchaseAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"coins.png"}}}`)(req)
	})

	_, stderr, _ := runIAPImport(t, []string{"iap", "import", "--app", "123456789", "--file", filePath, "--confirm", "--output", "json"})
	if !reserved {
		t.Fatalf("expected the screenshot upload to proceed despite the warning; stderr = %q", stderr)
	}
	for _, warning := range []string{
		`Warning: review screenshot "shots/coins.png" is 1000x1000 pixels, which matches no documented App Store screenshot size`,
		`Warning: review screenshot "shots/coins.png" has an alpha channel`,
	} {
		if got := strings.Count(stderr, warning); got != 1 {
			t.Fatalf("%q appeared %d times, want exactly 1; stderr = %q", warning, got, stderr)
		}
	}
}

func TestSubscriptionsReviewScreenshotsCreateUploadsTheCheckedBytes(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	path := filepath.Join(t.TempDir(), "review.png")
	writeReviewScreenshotPNG(t, path)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	checksum := reviewScreenshotFileMD5(t, path)

	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	var uploaded []byte
	var committedChecksum string
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/appStoreReviewScreenshot":
			// Replace the file at its path after the local check passed.
			if err := os.Remove(path); err != nil {
				t.Fatalf("remove checked file: %v", err)
			}
			writeJPEGNamed(t, path, 640, 920)
			return jsonResponse(http.StatusOK, `{"data":null}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/subscriptionAppStoreReviewScreenshots":
			return jsonResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png","fileSize":%d,"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/upload/shot-1","length":%d,"offset":0}]}}}`, len(original), len(original)))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			body, readErr := io.ReadAll(req.Body)
			if readErr != nil {
				t.Fatalf("read upload body: %v", readErr)
			}
			uploaded = body
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/subscriptionAppStoreReviewScreenshots/shot-1":
			var payload struct {
				Data struct {
					Attributes struct {
						SourceFileChecksum string `json:"sourceFileChecksum"`
					} `json:"attributes"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode commit: %v", err)
			}
			committedChecksum = payload.Data.Attributes.SourceFileChecksum
			return jsonResponse(http.StatusOK, `{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionAppStoreReviewScreenshots/shot-1":
			return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-1","attributes":{"fileName":"review.png","sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, checksum))
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	_, stderr, runErr := runRootCommand(t, []string{"subscriptions", "review", "screenshots", "create", "--subscription-id", "8000000001", "--file", path, "--output", "json"})
	if runErr != nil {
		t.Fatalf("expected success, got %v (stderr %q)", runErr, stderr)
	}
	if !bytes.Equal(uploaded, original) {
		t.Fatalf("uploaded %d bytes that differ from the %d checked bytes", len(uploaded), len(original))
	}
	if committedChecksum != checksum {
		t.Fatalf("committed checksum %q, want checksum of the checked bytes %q", committedChecksum, checksum)
	}
}

func TestSubscriptionsSetupRechecksReviewScreenshotReplacedAfterValidation(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	path := filepath.Join(t.TempDir(), "review.png")
	writeReviewScreenshotPNG(t, path)

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptionGroups/group-1/subscriptions", "filter[productId]=com.example.pro.monthly", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":""}}`))
	createdSubscription := false
	reg.Register(asctest.POST("/v1/subscriptions").JSONBody(`{"data":{"type":"subscriptions","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH"},"relationships":{"group":{"data":{"type":"subscriptionGroups","id":"group-1"}}}}}`), func(req *http.Request) (*http.Response, error) {
		createdSubscription = true
		writeJPEGNamed(t, path, 640, 920)
		return asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptions","id":"sub-1","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly","subscriptionPeriod":"ONE_MONTH","state":"MISSING_METADATA"}}}`)(req)
	})

	_, stderr, err := runRootCommand(t, []string{
		"subscriptions", "setup",
		"--group-id", "group-1",
		"--reference-name", "Pro Monthly",
		"--product-id", "com.example.pro.monthly",
		"--subscription-period", "ONE_MONTH",
		"--review-screenshot", path,
		"--output", "json",
	})
	if err == nil || !createdSubscription {
		t.Fatalf("run error = %v, subscription created = %t, stderr = %q; want rejection after subscription creation", err, createdSubscription, stderr)
	}
	if want := fmt.Sprintf("review screenshot %q is JPEG data but has a .png extension", path); !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err.Error(), want)
	}
}

func TestReviewScreenshotCreateReplace(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	path := filepath.Join(t.TempDir(), "review.png")
	writeReviewScreenshotPNG(t, path)
	checksum := fmt.Sprintf("%x", md5.Sum(reviewScreenshotPNG(t)))
	transparentPath := filepath.Join(t.TempDir(), "transparent.png")
	var transparent bytes.Buffer
	if err := png.Encode(&transparent, image.NewNRGBA(image.Rect(0, 0, 640, 920))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(transparentPath, transparent.Bytes(), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	// A tRNS chunk after the header makes black transparent without an alpha channel.
	transparentColorPath := filepath.Join(t.TempDir(), "transparent-color.png")
	chunk := []byte("\x00\x00\x00\x02tRNS\x00\x00")
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	if err := os.WriteFile(transparentColorPath, slices.Insert(reviewScreenshotPNG(t), 33, chunk...), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	products := []struct {
		name     string
		command  []string
		flag     string
		readPath string
		resource string
	}{
		{"iap", []string{"iap", "review-screenshots"}, "--iap-id", "/v2/inAppPurchases/123/appStoreReviewScreenshot", "inAppPurchaseAppStoreReviewScreenshots"},
		{"subscriptions", []string{"subscriptions", "review", "screenshots"}, "--subscription-id", "/v1/subscriptions/123/appStoreReviewScreenshot", "subscriptionAppStoreReviewScreenshots"},
	}
	for _, product := range products {
		for _, test := range []struct {
			name, remoteChecksum string
			file                 string
			options              []string
			wantWrites           []string
			wantErr              bool
			wantStderr           string
			wantError            string
		}{
			{name: "different", remoteChecksum: strings.Repeat("a", 32), options: []string{"--replace", "--confirm"}, wantWrites: []string{"DELETE /v1/" + product.resource + "/old", "POST /v1/" + product.resource}, wantErr: true, wantStderr: `Note: the previous review screenshot "old" was deleted.`},
			{name: "same", remoteChecksum: checksum, options: []string{"--replace", "--confirm"}},
			{name: "transparent", remoteChecksum: strings.Repeat("a", 32), file: transparentPath, options: []string{"--replace", "--confirm"}, wantErr: true, wantError: "--file has transparent pixels"},
			{name: "transparent color", remoteChecksum: strings.Repeat("a", 32), file: transparentColorPath, options: []string{"--replace", "--confirm"}, wantErr: true, wantError: "--file has transparent pixels"},
			{name: "unconfirmed", remoteChecksum: strings.Repeat("a", 32), options: []string{"--replace"}, wantErr: true, wantStderr: "--confirm is required"},
		} {
			t.Run(product.name+"/"+test.name, func(t *testing.T) {
				var writes []string
				deleted := false
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch {
					case req.Method == http.MethodGet && !deleted && (req.URL.Path == product.readPath || req.URL.Path == "/v1/"+product.resource+"/old"):
						_, _ = fmt.Fprintf(w, `{"data":{"type":%q,"id":"old","attributes":{"fileName":"old.png","fileSize":1,"sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, product.resource, test.remoteChecksum)
					case req.Method == http.MethodGet && req.URL.Path == product.readPath:
						w.WriteHeader(http.StatusNotFound)
						_, _ = io.WriteString(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found"}]}`)
					case req.Method == http.MethodDelete:
						writes = append(writes, req.Method+" "+req.URL.Path)
						deleted = true
						w.WriteHeader(http.StatusNoContent)
					case req.Method == http.MethodPost:
						writes = append(writes, req.Method+" "+req.URL.Path)
						w.WriteHeader(http.StatusUnprocessableEntity)
						_, _ = io.WriteString(w, `{"errors":[{"status":"422","code":"REFUSED","title":"Refused"}]}`)
					default:
						t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				t.Cleanup(server.Close)
				args := slices.Concat(product.command, []string{"create", product.flag, "123", "--file", cmp.Or(test.file, path), "--output", "json"}, test.options)
				_, stderr, err := runRootWithDeps(t, stubServerClient(t, server), args...)
				if (err != nil) != test.wantErr {
					t.Fatalf("error = %v, want error %t; stderr = %q", err, test.wantErr, stderr)
				}
				if test.wantError != "" && !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("error = %v, want %q", err, test.wantError)
				}
				if hint := shared.JSONRecoveryHint(err); len(writes) > 0 && !strings.Contains(hint, "previous review screenshot was already deleted") {
					t.Fatalf("JSON hint = %q, want the deletion", hint)
				}
				if !slices.Equal(writes, test.wantWrites) {
					t.Fatalf("writes = %v, want %v", writes, test.wantWrites)
				}
				if !strings.Contains(stderr, test.wantStderr) {
					t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
				}
			})
		}
	}
}

func TestVersionImageUploadWarnsAboutAScreenshotSize(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "paywall.png")
	writeOpaquePNG(t, imagePath, 402, 874)
	reservations := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			reservations++
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Conflict"}]}`)
	}))
	t.Cleanup(server.Close)

	for _, test := range []struct{ product, action, want string }{
		{"subscriptions", "upload", "asc subscriptions review screenshots create"},
		{"iap", "create", "asc iap review-screenshots create"},
	} {
		t.Run(test.product, func(t *testing.T) {
			reservations = 0
			_, stderr, err := runRootWithDeps(t, stubServerClient(t, server), test.product, "versions", "images", test.action, "--version-id", "version-1", "--file", imagePath)
			if err == nil {
				t.Fatal("expected the reservation to fail")
			}
			if reservations != 1 {
				t.Fatalf("reservations = %d, want 1", reservations)
			}
			if !strings.Contains(stderr, "is 402x874 pixels, but App Store Connect asks for a promotional image of 1024x1024 pixels") || !strings.Contains(stderr, test.want) {
				t.Fatalf("stderr = %q", stderr)
			}
		})
	}
}
