package assets

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func newAssetsBenchmarkClient(b *testing.B, rt http.RoundTripper) *asc.Client {
	b.Helper()
	b.Setenv("ASC_MAX_RETRIES", "0")
	b.Setenv("ASC_BASE_DELAY", "1ms")

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		b.Fatalf("marshal key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	keyPath := filepath.Join(b.TempDir(), "AuthKey_BENCH.p8")
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		b.Fatalf("write private key: %v", err)
	}
	client, err := asc.NewClientWithHTTPClient("KEY_ID", "ISSUER_ID", keyPath, &http.Client{Transport: rt})
	if err != nil {
		b.Fatalf("NewClientWithHTTPClient: %v", err)
	}
	return client
}

func writeAssetsBenchmarkPNG(b *testing.B, dir, name string, seed int) string {
	b.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.Fatalf("MkdirAll: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 1242, 2688))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	img.SetRGBA(0, 0, color.RGBA{R: byte(seed), G: byte(seed >> 8), B: 42, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		b.Fatalf("encode png: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		b.Fatalf("write png: %v", err)
	}
	return path
}

func readBenchRequestSize(req *http.Request) (int64, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return 0, err
	}
	var payload struct {
		Data struct {
			Attributes struct {
				FileSize int64 `json:"fileSize"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return 0, err
	}
	return payload.Data.Attributes.FileSize, nil
}

func BenchmarkUploadScreenshotsFanoutStandardLatency(b *testing.B) {
	b.Cleanup(asc.SetMediaPollIntervalsForTest(time.Millisecond, time.Millisecond))

	locales := []string{"en-US", "fr-FR", "de-DE", "es-ES", "ja", "ko", "pt-BR", "zh-Hans"}
	rootDir := b.TempDir()
	localeAssets := make([]screenshotLocaleAssetFiles, 0, len(locales))
	localizationsJSON := make([]map[string]any, 0, len(locales))
	for li, locale := range locales {
		localeDir := filepath.Join(rootDir, locale)
		files := make([]string, 0, 3)
		for fi := 1; fi <= 3; fi++ {
			files = append(files, writeAssetsBenchmarkPNG(b, localeDir, fmt.Sprintf("0%d-screen.png", fi), li*16+fi))
		}
		localeAssets = append(localeAssets, screenshotLocaleAssetFiles{Locale: locale, Files: files})
		localizationsJSON = append(localizationsJSON, map[string]any{
			"type":       "appStoreVersionLocalizations",
			"id":         "loc-" + locale,
			"attributes": map[string]any{"locale": locale},
		})
	}
	locBodyBytes, err := json.Marshal(map[string]any{"data": localizationsJSON, "links": map[string]string{}})
	if err != nil {
		b.Fatalf("marshal localizations: %v", err)
	}
	locBody := string(locBodyBytes)

	const simulatedRTT = 10 * time.Millisecond
	var nextAssetID atomic.Int64
	var reqCount atomic.Int64

	rt := assetsUploadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		reqCount.Add(1)
		timer := time.NewTimer(simulatedRTT)
		select {
		case <-timer.C:
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
			return assetsJSONResponse(http.StatusOK, locBody)
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appStoreVersionLocalizations/") && strings.HasSuffix(req.URL.Path, "/appScreenshotSets"):
			locID := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/appStoreVersionLocalizations/"), "/appScreenshotSets")
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshotSets","id":"set-%s","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`, locID))
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshotSets/") && strings.HasSuffix(req.URL.Path, "/appScreenshots"):
			return assetsJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshotSets/") && strings.HasSuffix(req.URL.Path, "/relationships/appScreenshots"):
			return assetsJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			size, err := readBenchRequestSize(req)
			if err != nil {
				return nil, err
			}
			id := fmt.Sprintf("new-%d", nextAssetID.Add(1))
			return assetsJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/%s","length":%d,"offset":0}]}}}`, id, id, size))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return assetsJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`, id))
		case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/appScreenshots/"):
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			return assetsJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"sourceFileChecksum":"settled","assetDeliveryState":{"state":"COMPLETE"}}}}`, id))
		case req.Method == http.MethodPatch && strings.HasSuffix(req.URL.Path, "/relationships/appScreenshots"):
			return assetsJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})

	origTransport := http.DefaultTransport
	http.DefaultTransport = rt
	b.Cleanup(func() { http.DefaultTransport = origTransport })

	client := newAssetsBenchmarkClient(b, rt)
	deps := newAssetsUploadTestDeps()
	b.Setenv("ASC_APP_ID", "100")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := uploadScreenshotsFanout(context.Background(), screenshotUploadFanoutConfig{
			Deps:                  deps,
			Client:                client,
			AppID:                 "100",
			Version:               "1.2.3",
			VersionID:             "version-1",
			Platform:              "IOS",
			RootPath:              rootDir,
			DisplayType:           "APP_IPHONE_65",
			MaxScreenshots:        appScreenshotSetMaxScreenshots,
			LocaleAssets:          localeAssets,
			LocaleAssetsCanonical: true,
		}); err != nil {
			b.Fatalf("uploadScreenshotsFanout: %v", err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(reqCount.Load())/float64(b.N), "req/op")
}

func TestUploadScreenshotsFanoutBoundsConcurrencyAndPreservesOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		locales := []string{"en-US", "fr-FR", "de-DE", "es-ES", "ja", "ko"}
		rootDir := t.TempDir()
		localeAssets := make([]screenshotLocaleAssetFiles, 0, len(locales))
		localizations := make([]map[string]any, 0, len(locales))
		for _, locale := range locales {
			localeDir := filepath.Join(rootDir, locale)
			if err := os.MkdirAll(localeDir, 0o755); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			file := writeAssetsTestPNGWithSize(t, localeDir, "01-home.png", 1242, 2688)
			localeAssets = append(localeAssets, screenshotLocaleAssetFiles{Locale: locale, Files: []string{file}})
			localizations = append(localizations, map[string]any{
				"type":       "appStoreVersionLocalizations",
				"id":         "loc-" + locale,
				"attributes": map[string]any{"locale": locale},
			})
		}
		locBody, err := json.Marshal(map[string]any{"data": localizations, "links": map[string]string{}})
		if err != nil {
			t.Fatalf("marshal localizations: %v", err)
		}

		client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations" {
				writeAssetsTestJSON(w, http.StatusOK, string(locBody))
				return
			}
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}))

		var (
			mu       sync.Mutex
			inFlight int
			peak     int
		)
		release := make(chan struct{})
		type outcome struct {
			result asc.AppScreenshotFanoutUploadResult
			err    error
		}
		done := make(chan outcome, 1)
		go func() {
			res, runErr := uploadScreenshotsFanout(context.Background(), screenshotUploadFanoutConfig{
				Deps:                  newAssetsUploadTestDeps(),
				Client:                client,
				VersionID:             "version-1",
				DisplayType:           "APP_IPHONE_65",
				LocaleAssets:          localeAssets,
				LocaleAssetsCanonical: true,
				ExecuteUpload: func(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], _ string) (asc.AppScreenshotUploadResult, error) {
					_, _ = fmt.Fprintln(cfg.Deps.IO.ErrOut, "uploading "+cfg.LocalizationID)
					mu.Lock()
					inFlight++
					peak = max(peak, inFlight)
					mu.Unlock()
					select {
					case <-release:
					case <-ctx.Done():
						return asc.AppScreenshotUploadResult{}, ctx.Err()
					}
					mu.Lock()
					inFlight--
					mu.Unlock()
					return asc.AppScreenshotUploadResult{
						VersionLocalizationID: cfg.LocalizationID,
						SetID:                 "set-" + cfg.LocalizationID,
						DisplayType:           cfg.DisplayType,
						Total:                 1,
						Uploaded:              1,
					}, nil
				},
			})
			done <- outcome{result: res, err: runErr}
		}()

		synctest.Wait()
		mu.Lock()
		blocked := inFlight
		mu.Unlock()
		if blocked != defaultScreenshotFanoutConcurrency {
			close(release)
			<-done
			t.Fatalf("in-flight fanout locales = %d, want %d", blocked, defaultScreenshotFanoutConcurrency)
		}
		close(release)

		out := <-done
		if out.err != nil {
			t.Fatalf("uploadScreenshotsFanout() error: %v", out.err)
		}
		if peak != defaultScreenshotFanoutConcurrency {
			t.Fatalf("peak concurrent fanout locales = %d, want %d", peak, defaultScreenshotFanoutConcurrency)
		}
		gotLocales := make([]string, 0, len(out.result.Localizations))
		for _, loc := range out.result.Localizations {
			gotLocales = append(gotLocales, loc.Locale)
		}
		if !slices.Equal(gotLocales, locales) {
			t.Fatalf("result locales = %v, want %v", gotLocales, locales)
		}
	})
}

func TestSettleExistingScreenshotChecksumsRunsConcurrently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		t.Cleanup(asc.SetMediaPollIntervalsForTest(time.Millisecond, time.Millisecond))

		screenshots := make([]asc.Resource[asc.AppScreenshotAttributes], 5)
		for i := range screenshots {
			screenshots[i] = asc.Resource[asc.AppScreenshotAttributes]{
				Type: asc.ResourceTypeAppScreenshots,
				ID:   fmt.Sprintf("shot-%d", i+1),
				Attributes: asc.AppScreenshotAttributes{
					FileName:           fmt.Sprintf("0%d.png", i+1),
					AssetDeliveryState: &asc.AssetDeliveryState{State: "COMPLETE"},
				},
			}
		}

		var inFlight atomic.Int32
		release := make(chan struct{})
		client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			inFlight.Add(1)
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
			id := strings.TrimPrefix(req.URL.Path, "/v1/appScreenshots/")
			writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appScreenshots","id":%q,"attributes":{"sourceFileChecksum":"sum-%s","assetDeliveryState":{"state":"COMPLETE"}}}}`, id, id))
		}))

		type result struct {
			settled []asc.Resource[asc.AppScreenshotAttributes]
			err     error
		}
		done := make(chan result, 1)
		go func() {
			settled, err := settleExistingScreenshotChecksums(context.Background(), io.Discard, client, screenshots)
			done <- result{settled: settled, err: err}
		}()

		synctest.Wait()
		if got := int(inFlight.Load()); got != len(screenshots) {
			close(release)
			<-done
			t.Fatalf("settlement requests in flight = %d, want %d", got, len(screenshots))
		}
		close(release)

		res := <-done
		if res.err != nil {
			t.Fatalf("settleExistingScreenshotChecksums() error: %v", res.err)
		}
		for i, item := range res.settled {
			want := "sum-" + item.ID
			if item.Attributes.SourceFileChecksum != want {
				t.Fatalf("settled[%d].SourceFileChecksum = %q, want %q", i, item.Attributes.SourceFileChecksum, want)
			}
		}
	})
}

func TestPrepareAppScreenshotUploadSkipsInventoryReadsForNewSet(t *testing.T) {
	dir := t.TempDir()
	filePath := writeAssetsTestPNGWithSize(t, dir, "01-home.png", 1242, 2688)

	var reads []string
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets":
			reads = append(reads, req.URL.Path)
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appScreenshotSets","id":"set-new","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	}))

	deps := newAssetsUploadTestDeps()
	prepared, err := prepareAppScreenshotUpload(context.Background(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
		Deps:           deps,
		Client:         client,
		LocalizationID: "LOC_123",
		DisplayType:    "APP_IPHONE_65",
		RootPath:       dir,
		Files:          []string{filePath},
		MaxScreenshots: appScreenshotSetMaxScreenshots,
		RequestContext: deps.Timeout,
		UploadContext:  assetUploadContext(deps),
		Access:         appStoreVersionScreenshotSetAccess,
	})
	if err != nil {
		t.Fatalf("prepareAppScreenshotUpload() error: %v", err)
	}
	if prepared.Set.ID != "set-new" || len(prepared.OrderedIDs) != 0 || len(prepared.Files) != 1 {
		t.Fatalf("unexpected prepared state: %+v", prepared)
	}
	if !slices.Equal(reads, []string{"/v1/appStoreVersionLocalizations/LOC_123/appScreenshotSets"}) {
		t.Fatalf("unexpected inventory reads for new set: %v", reads)
	}
}

func TestUploadScreenshotsFanoutStopsDispatchOnFirstError(t *testing.T) {
	locales := []string{"en-US", "fr-FR"}
	localizations := `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US"}},{"type":"appStoreVersionLocalizations","id":"loc-fr","attributes":{"locale":"fr-FR"}}],"links":{}}`
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations" {
			writeAssetsTestJSON(w, http.StatusOK, localizations)
			return
		}
		t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
	}))

	_, err := uploadScreenshotsFanout(context.Background(), screenshotUploadFanoutConfig{
		Deps:                  newAssetsUploadTestDeps(),
		Client:                client,
		VersionID:             "version-1",
		DisplayType:           "APP_IPHONE_65",
		LocaleAssets:          []screenshotLocaleAssetFiles{{Locale: locales[0], Files: []string{"a.png"}}, {Locale: locales[1], Files: []string{"b.png"}}},
		LocaleAssetsCanonical: true,
		ExecuteUpload: func(_ context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], _ string) (asc.AppScreenshotUploadResult, error) {
			return asc.AppScreenshotUploadResult{}, errors.New("boom " + cfg.LocalizationID)
		},
	})
	if err == nil || !strings.Contains(err.Error(), "upload locale en-US: boom loc-en") {
		t.Fatalf("expected deterministic first locale error en-US, got %v", err)
	}
}
