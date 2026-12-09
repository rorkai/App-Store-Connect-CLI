package assets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// Locales validate together, but a locale that fails validation must leave
// the locales after it unwritten and unreported, as it did when locales ran
// one after another.
func TestUploadScreenshotsFanoutLeavesLocalesAfterAFailureUntouched(t *testing.T) {
	locales := []string{"en-US", "fr-FR", "de-DE", "es-ES"}
	tests := []struct {
		name        string
		dryRun      bool
		full        []string
		wantLocales []string
		wantErr     string
	}{
		{name: "dry run", dryRun: true, full: []string{"fr-FR", "de-DE"}, wantLocales: []string{"en-US"}, wantErr: "upload locale fr-FR: "},
		{name: "upload", full: []string{"en-US"}, wantLocales: []string{}, wantErr: "upload locale en-US: "},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rootDir := t.TempDir()
			localeAssets := make([]screenshotLocaleAssetFiles, 0, len(locales))
			localizations := make([]string, 0, len(locales))
			for _, locale := range locales {
				localeDir := filepath.Join(rootDir, locale)
				if err := os.MkdirAll(localeDir, 0o755); err != nil {
					t.Fatalf("MkdirAll: %v", err)
				}
				file := writeAssetsTestPNGWithSize(t, localeDir, "01-home.png", 1242, 2688)
				localeAssets = append(localeAssets, screenshotLocaleAssetFiles{Locale: locale, Files: []string{file}})
				localizations = append(localizations, fmt.Sprintf(`{"type":"appStoreVersionLocalizations","id":"loc-%s","attributes":{"locale":%q}}`, locale, locale))
			}
			existing := make([]string, 0, appScreenshotSetMaxScreenshots)
			for index := range appScreenshotSetMaxScreenshots {
				existing = append(existing, fmt.Sprintf(`{"type":"appScreenshots","id":"shot-%d","attributes":{"fileName":"existing-%d.png","assetDeliveryState":{"state":"COMPLETE"}}}`, index, index))
			}

			var (
				mu             sync.Mutex
				writes         []string
				lastListedOnce sync.Once
				lastListed     = make(chan struct{})
			)
			client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet {
					mu.Lock()
					writes = append(writes, req.Method+" "+req.URL.Path)
					mu.Unlock()
					writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`)
					return
				}
				if req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations" {
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+strings.Join(localizations, ",")+`],"links":{}}`)
					return
				}
				if locale, ok := strings.CutPrefix(req.URL.Path, "/v1/appStoreVersionLocalizations/loc-"); ok {
					locale = strings.TrimSuffix(locale, "/appScreenshotSets")
					if locale == locales[len(locales)-1] {
						lastListedOnce.Do(func() { close(lastListed) })
					}
					if !slices.Contains(test.full, locale) {
						writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
						return
					}
					writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appScreenshotSets","id":"set-%s","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`, locale))
					return
				}
				if strings.HasPrefix(req.URL.Path, "/v1/appScreenshotSets/set-") {
					// Hold the failure until every locale is under way.
					select {
					case <-lastListed:
					case <-req.Context().Done():
						return
					}
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+strings.Join(existing, ",")+`],"links":{}}`)
					return
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			}))

			result, err := uploadScreenshotsFanout(context.Background(), screenshotUploadFanoutConfig{
				Deps:                  newAssetsUploadTestDeps(),
				Client:                client,
				VersionID:             "version-1",
				DisplayType:           "APP_IPHONE_65",
				RootPath:              rootDir,
				LocaleAssets:          localeAssets,
				LocaleAssetsCanonical: true,
				DryRun:                test.dryRun,
				MaxScreenshots:        appScreenshotSetMaxScreenshots,
			})

			if err == nil || !strings.Contains(err.Error(), test.wantErr) || !strings.Contains(err.Error(), "no upload slots remain") {
				t.Fatalf("uploadScreenshotsFanout() error = %v, want the slot limit of %q", err, test.wantErr)
			}
			gotLocales := make([]string, 0, len(result.Localizations))
			for _, localization := range result.Localizations {
				gotLocales = append(gotLocales, localization.Locale)
			}
			if !slices.Equal(gotLocales, test.wantLocales) {
				t.Fatalf("reported locales = %v, want %v", gotLocales, test.wantLocales)
			}
			if len(writes) != 0 {
				t.Fatalf("writes after a locale failed validation: %v", writes)
			}
		})
	}
}

// A failed settlement wait cancels the others; the failure must be reported,
// not one of the cancellations.
func TestSettleExistingScreenshotChecksumsReportsTheFailureNotACancellation(t *testing.T) {
	screenshots := make([]asc.Resource[asc.AppScreenshotAttributes], 2)
	for index := range screenshots {
		screenshots[index] = asc.Resource[asc.AppScreenshotAttributes]{
			Type: asc.ResourceTypeAppScreenshots,
			ID:   fmt.Sprintf("shot-%d", index+1),
			Attributes: asc.AppScreenshotAttributes{
				AssetDeliveryState: &asc.AssetDeliveryState{State: "COMPLETE"},
			},
		}
	}
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/v1/appScreenshots/shot-1" {
			<-req.Context().Done()
			return
		}
		writeAssetsTestJSON(w, http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"This request is forbidden for security reasons","detail":"Apple forbidden detail."}]}`)
	}))

	_, err := settleExistingScreenshotChecksums(context.Background(), io.Discard, client, screenshots)

	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("settleExistingScreenshotChecksums() error = %v, want Apple's HTTP 403", err)
	}
}
