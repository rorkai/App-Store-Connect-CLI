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
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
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
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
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

func TestUploadScreenshotsFanoutCapsTotalUploadsAtConcurrency(t *testing.T) {
	for _, concurrency := range []int{1, 3} {
		t.Run(fmt.Sprintf("concurrency %d", concurrency), func(t *testing.T) {
			locales := []string{"en-US", "fr-FR", "de-DE", "ja"}
			localeAssets := make([]screenshotLocaleAssetFiles, 0, len(locales))
			localizations := make([]map[string]any, 0, len(locales))
			for _, locale := range locales {
				localeAssets = append(localeAssets, screenshotLocaleAssetFiles{Locale: locale, Files: []string{locale + "-1.png", locale + "-2.png", locale + "-3.png"}})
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
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			}))

			previous := uploadOneScreenshot
			t.Cleanup(func() { uploadOneScreenshot = previous })
			var inFlight, peak atomic.Int32
			uploadOneScreenshot = func(_ context.Context, _ io.Writer, _ *asc.Client, _, filePath, _ string, _ openedScreenshotFiles) (asc.AssetUploadResultItem, screenshotPendingAsset, error) {
				current := inFlight.Add(1)
				for {
					seen := peak.Load()
					if current <= seen || peak.CompareAndSwap(seen, current) {
						break
					}
				}
				time.Sleep(5 * time.Millisecond)
				inFlight.Add(-1)
				return asc.AssetUploadResultItem{AssetID: filePath, FileName: filePath}, screenshotPendingAsset{}, nil
			}

			synctest.Test(t, func(t *testing.T) {
				_, err = uploadScreenshotsFanout(withScreenshotUploadConcurrency(context.Background(), concurrency), screenshotUploadFanoutConfig{
					Deps:                  newAssetsUploadTestDeps(),
					Client:                client,
					VersionID:             "version-1",
					DisplayType:           "APP_IPHONE_65",
					LocaleAssets:          localeAssets,
					LocaleAssetsCanonical: true,
					ExecuteUpload: func(ctx context.Context, cfg screenshotUploadConfig[asc.AppScreenshotUploadResult], _ string) (asc.AppScreenshotUploadResult, error) {
						progress, uploadErr := uploadScreenshotsWithOrderStateWithOpenedFiles(ctx, nil, shared.ContextWithTimeout, nil, "set-"+cfg.LocalizationID, nil, cfg.Files, "", false, false, nil)
						return asc.AppScreenshotUploadResult{
							VersionLocalizationID: cfg.LocalizationID,
							Total:                 len(cfg.Files),
							Uploaded:              len(progress.Results),
						}, uploadErr
					},
				})
			})
			if err != nil {
				t.Fatalf("uploadScreenshotsFanout() error: %v", err)
			}
			if got := int(peak.Load()); got != concurrency {
				t.Fatalf("peak uploads in flight across locales = %d, want %d", got, concurrency)
			}
		})
	}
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

func TestPrepareAppScreenshotUploadCreationConflict(t *testing.T) {
	const match = `{"type":"appScreenshotSets","id":"set-1","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}`
	for _, tc := range []struct {
		name, sets, code string
		wantLists        int
		recover          bool
	}{
		{"concurrent create", match, "STATE_ERROR", 2, true},
		{"unrelated conflict", match, "ENTITY_ERROR.ATTRIBUTE.INVALID.INVALID_STATE", 1, false},
		{"no matching device", strings.Replace(match, "APP_IPHONE_65", "APP_IPHONE_67", 1), "STATE_ERROR", 2, false},
		{"ambiguous", match + "," + strings.Replace(match, "set-1", "set-2", 1), "STATE_ERROR", 2, false},
		{"wrong resource", strings.Replace(match, "appScreenshotSets", "appScreenshots", 1), "STATE_ERROR", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lists, creates, inventories int
			client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/appStoreVersionLocalizations/LOC/appScreenshotSets":
					lists++
					if lists == 1 {
						writeAssetsTestJSON(w, http.StatusOK, `{"data":[]}`)
						return
					}
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+tc.sets+`]}`)
				case "POST /v1/appScreenshotSets":
					creates++
					writeAssetsTestJSON(w, http.StatusConflict, `{"errors":[{"status":"409","code":"`+tc.code+`","title":"Conflict"}]}`)
				case "GET /v1/appScreenshotSets/set-1/appScreenshots", "GET /v1/appScreenshotSets/set-1/relationships/appScreenshots":
					inventories++
					writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshots","id":"existing"}]}`)
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
			}))
			prepared, err := prepareAppScreenshotUpload(t.Context(), screenshotUploadConfig[asc.AppScreenshotUploadResult]{
				Deps: newAssetsUploadTestDeps(), Client: client, LocalizationID: "LOC", DisplayType: "APP_IPHONE_65",
				Files: []string{"new.png"}, Access: appStoreVersionScreenshotSetAccess,
			})
			if creates != 1 || lists != tc.wantLists {
				t.Fatalf("creation conflict: %d creates, %d lists, err=%v", creates, lists, err)
			}
			if tc.recover {
				if err != nil || prepared.Set.ID != "set-1" || inventories != 2 || !slices.Equal(prepared.OrderedIDs, []string{"existing"}) {
					t.Fatalf("recovered set: %+v, inventory requests=%d, err=%v", prepared, inventories, err)
				}
			} else if !errors.Is(err, asc.ErrConflict) || inventories != 0 {
				t.Fatalf("expected original conflict before inventory, got %v, requests=%d", err, inventories)
			}
		})
	}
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
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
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
			synctest.Test(t, func(t *testing.T) {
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
		})
	}
}

// A failed settlement wait cancels the others; the failure must be reported,
// not one of the cancellations.
func TestSettleExistingScreenshotChecksumsReportsTheFailureNotACancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
	})
}

// Locales that fail while uploading at the same moment must each keep their
// own failure file and each be named in the error.
func TestUploadScreenshotsFanoutKeepsEveryConcurrentUploadFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	locales := []string{"en-US", "fr-FR"}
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

	var reserving sync.WaitGroup
	reserving.Add(len(locales))
	bothReserving := make(chan struct{})
	go func() {
		reserving.Wait()
		close(bothReserving)
	}()
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+strings.Join(localizations, ",")+`],"links":{}}`)
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/appScreenshotSets"):
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshotSets":
			var body struct {
				Data struct {
					Relationships struct {
						Localization struct {
							Data struct {
								ID string `json:"id"`
							} `json:"data"`
						} `json:"appStoreVersionLocalization"`
					} `json:"relationships"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("decode screenshot set create: %v", err)
			}
			writeAssetsTestJSON(w, http.StatusCreated, fmt.Sprintf(`{"data":{"type":"appScreenshotSets","id":"set-%s","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}}`, body.Data.Relationships.Localization.Data.ID))
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			// Fail only once both locales are uploading.
			reserving.Done()
			select {
			case <-bothReserving:
			case <-req.Context().Done():
				return
			}
			writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`)
		}
	}))
	deps := newAssetsUploadTestDeps()
	deps.Now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }

	result, err := uploadScreenshotsFanout(context.Background(), screenshotUploadFanoutConfig{
		Deps:                  deps,
		Client:                client,
		VersionID:             "version-1",
		DisplayType:           "APP_IPHONE_65",
		RootPath:              rootDir,
		LocaleAssets:          localeAssets,
		LocaleAssetsCanonical: true,
		MaxScreenshots:        appScreenshotSetMaxScreenshots,
	})

	for _, locale := range locales {
		if err == nil || !strings.Contains(err.Error(), "upload locale "+locale+": ") {
			t.Fatalf("uploadScreenshotsFanout() error = %v, want it to name %s", err, locale)
		}
	}
	if len(result.Localizations) != len(locales) {
		t.Fatalf("reported localizations = %+v, want one per locale", result.Localizations)
	}
	artifacts := make(map[string]bool, len(locales))
	for _, localization := range result.Localizations {
		artifact, loadErr := loadScreenshotUploadFailureArtifact(deps, localization.FailureArtifactPath)
		if loadErr != nil {
			t.Fatalf("load failure artifact for %s: %v", localization.Locale, loadErr)
		}
		if artifact.VersionLocalizationID != "loc-"+localization.Locale {
			t.Fatalf("failure artifact %q for %s belongs to %q", localization.FailureArtifactPath, localization.Locale, artifact.VersionLocalizationID)
		}
		artifacts[localization.FailureArtifactPath] = true
	}
	if len(artifacts) != len(locales) {
		t.Fatalf("failure artifacts = %v, want one per locale", artifacts)
	}
}

// A replacement deletes, so a later locale must not start writing while an
// earlier locale is still writing, and not at all once that locale failed.
func TestUploadScreenshotsFanoutReplacesOneLocaleAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		locales := []string{"en-US", "fr-FR"}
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

		var (
			mu     sync.Mutex
			writes []string
		)
		release := make(chan struct{})
		client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			localizationID, isLocalization := strings.CutPrefix(req.URL.Path, "/v1/appStoreVersionLocalizations/")
			switch {
			case req.Method != http.MethodGet:
				body, _ := io.ReadAll(req.Body)
				mu.Lock()
				writes = append(writes, req.Method+" "+req.URL.Path+" "+string(body))
				mu.Unlock()
				select {
				case <-release:
				case <-req.Context().Done():
					return
				}
				writeAssetsTestJSON(w, http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`)
			case req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+strings.Join(localizations, ",")+`],"links":{}}`)
			case req.URL.Path == "/v1/appStoreVersions/version-1":
				writeAssetsTestJSON(w, http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"100"}}}}}`)
			case isLocalization && strings.HasSuffix(localizationID, "/appScreenshotSets"):
				writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
			case isLocalization:
				writeAssetsTestJSON(w, http.StatusOK, fmt.Sprintf(`{"data":{"type":"appStoreVersionLocalizations","id":%q,"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`, localizationID))
			default:
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
				writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`)
			}
		}))

		done := make(chan error, 1)
		go func() {
			_, err := uploadScreenshotsFanout(context.Background(), screenshotUploadFanoutConfig{
				Deps:                  newAssetsUploadTestDeps(),
				Client:                client,
				AppID:                 "100",
				VersionID:             "version-1",
				DisplayType:           "APP_IPHONE_65",
				RootPath:              rootDir,
				LocaleAssets:          localeAssets,
				LocaleAssetsCanonical: true,
				Replace:               true,
				MaxScreenshots:        appScreenshotSetMaxScreenshots,
			})
			done <- err
		}()

		synctest.Wait()
		close(release)
		err := <-done

		if err == nil || !strings.Contains(err.Error(), "upload locale en-US: ") {
			t.Fatalf("uploadScreenshotsFanout() error = %v, want the en-US failure", err)
		}
		if len(writes) != 1 || !strings.Contains(writes[0], "loc-en-US") {
			t.Fatalf("writes = %v, want only the en-US screenshot set create", writes)
		}
	})
}

// With several failures the root prints nothing once one of them is already
// on stderr, so a failure that did not print itself must not be lost.
func TestUploadScreenshotsFanoutPrintsAFailureThatDidNotReportItself(t *testing.T) {
	t.Chdir(t.TempDir())
	locales := []string{"en-US", "fr-FR"}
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

	const serverError = `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`
	var frenchUploadingOnce sync.Once
	frenchUploading := make(chan struct{})
	client := newAssetsUploadTestHandlerClient(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[`+strings.Join(localizations, ",")+`],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/loc-en-US/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[{"type":"appScreenshotSets","id":"set-en","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersionLocalizations/loc-fr-FR/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-en/appScreenshots":
			writeAssetsTestJSON(w, http.StatusOK, `{"data":[],"links":{}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appScreenshotSets/set-en/relationships/appScreenshots":
			// en-US fails its order read only once fr-FR is uploading.
			select {
			case <-frenchUploading:
			case <-req.Context().Done():
				return
			}
			writeAssetsTestJSON(w, http.StatusInternalServerError, serverError)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshotSets":
			writeAssetsTestJSON(w, http.StatusCreated, `{"data":{"type":"appScreenshotSets","id":"set-fr","attributes":{"screenshotDisplayType":"APP_IPHONE_65"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appScreenshots":
			frenchUploadingOnce.Do(func() { close(frenchUploading) })
			writeAssetsTestJSON(w, http.StatusInternalServerError, serverError)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			writeAssetsTestJSON(w, http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`)
		}
	}))
	deps, _, stderr := newAssetsTestDeps(nil)

	_, err := uploadScreenshotsFanout(context.Background(), screenshotUploadFanoutConfig{
		Deps:                  deps,
		Client:                client,
		VersionID:             "version-1",
		DisplayType:           "APP_IPHONE_65",
		RootPath:              rootDir,
		LocaleAssets:          localeAssets,
		LocaleAssetsCanonical: true,
		MaxScreenshots:        appScreenshotSetMaxScreenshots,
	})

	for _, locale := range locales {
		if err == nil || !strings.Contains(err.Error(), "upload locale "+locale+": ") {
			t.Fatalf("uploadScreenshotsFanout() error = %v, want it to name %s", err, locale)
		}
	}
	if !strings.Contains(stderr.String(), "Error: screenshots upload: upload locale en-US: ") {
		t.Fatalf("stderr = %q, want the en-US failure printed", stderr.String())
	}
}

// Listing a whole version must stay within the request bound and start no
// further locale after a failure.
func TestMediaListReadsAFewLocalesAtATimeAndStopsAfterAFailure(t *testing.T) {
	localizations := make([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], 3*defaultScreenshotFanoutConcurrency)
	for i := range localizations {
		localizations[i].ID = fmt.Sprintf("loc-%02d", i)
		localizations[i].Attributes.Locale = fmt.Sprintf("l-%02d", i)
	}
	for _, fail := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var mu sync.Mutex
			started, inFlight, peak := 0, 0, 0
			got, err := fetchMediaListForAllLocalizations(newAssetsUploadTestDeps(), "previews", "version-1", localizations, func(_, id string) (string, error) {
				mu.Lock()
				started++
				inFlight++
				peak = max(peak, inFlight)
				mu.Unlock()
				time.Sleep(time.Second)
				mu.Lock()
				defer mu.Unlock()
				inFlight--
				if fail {
					return "", errors.New("refused")
				}
				return id, nil
			})
			if peak != defaultScreenshotFanoutConcurrency {
				t.Fatalf("peak = %d, want %d", peak, defaultScreenshotFanoutConcurrency)
			}
			if fail && (err == nil || started != defaultScreenshotFanoutConcurrency) {
				t.Fatalf("started %d locales, error %v, want none after the failed ones", started, err)
			}
			if !fail && (err != nil || len(got) != len(localizations) || got[5] != "loc-05") {
				t.Fatalf("results = %v, error %v, want every locale in order", got, err)
			}
		})
	}
}
