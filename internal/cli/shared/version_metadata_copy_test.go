package shared

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestFindSourceAppStoreVersionResolvesVersionIDAndClassifiesNotFound(t *testing.T) {
	sourceID := "25cf71e3-2ef7-4d50-99fd-32cc13dba0a1"
	otherAppID := "35cf71e3-2ef7-4d50-99fd-32cc13dba0a1"
	otherPlatformID := "45cf71e3-2ef7-4d50-99fd-32cc13dba0a1"
	versionBodies := map[string]string{
		sourceID:        `{"data":{"type":"appStoreVersions","id":"` + sourceID + `","attributes":{"versionString":"1.9","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`,
		otherAppID:      `{"data":{"type":"appStoreVersions","id":"` + otherAppID + `","attributes":{"versionString":"1.9","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-2"}}}}}`,
		otherPlatformID: `{"data":{"type":"appStoreVersions","id":"` + otherPlatformID + `","attributes":{"versionString":"1.9","platform":"MAC_OS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`,
	}
	client := newAppResolutionTestClient(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appStoreVersions":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
			}, nil
		case req.Method == http.MethodGet && versionBodies[strings.TrimPrefix(req.URL.Path, "/v1/appStoreVersions/")] != "":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(versionBodies[strings.TrimPrefix(req.URL.Path, "/v1/appStoreVersions/")])),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)),
			}, nil
		}
	})

	found, err := findSourceAppStoreVersion(context.Background(), client, "app-1", "IOS", sourceID, "dest-version")
	if err != nil {
		t.Fatalf("findSourceAppStoreVersion(UUID) error = %v", err)
	}
	if found.ID != sourceID {
		t.Fatalf("found.ID = %q, want %q", found.ID, sourceID)
	}

	_, err = findSourceAppStoreVersion(context.Background(), client, "app-1", "IOS", "9.9.9", "dest-version")
	if !errors.Is(err, asc.ErrNotFound) {
		t.Fatalf("expected asc.ErrNotFound, got %v", err)
	}
	diag, ok := DiagnosticFromError(err)
	if !ok || diag.Code != DiagnosticResourceNotFound || diag.Parameter != "--copy-metadata-from" {
		t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on --copy-metadata-from", diag, ok)
	}

	for _, mismatchID := range []string{otherAppID, otherPlatformID} {
		_, err = findSourceAppStoreVersion(context.Background(), client, "app-1", "IOS", mismatchID, "dest-version")
		diag, ok = DiagnosticFromError(err)
		if !ok || diag.Code != DiagnosticInvalidInput || diag.Parameter != "--copy-metadata-from" {
			t.Fatalf("findSourceAppStoreVersion(%s) diagnostic = %+v (ok=%v), want invalid_input on --copy-metadata-from", mismatchID, diag, ok)
		}
	}
}

func newVersionMetadataCopyTestClient(t *testing.T, locales int, patch func(*http.Request) *http.Response) *asc.Client {
	t.Helper()
	localizations := func(prefix string) string {
		items := make([]string, locales)
		for i := range items {
			items[i] = fmt.Sprintf(`{"type":"appStoreVersionLocalizations","id":"%s-%d","attributes":{"locale":"l%d","description":"d%d"}}`, prefix, i, i, i)
		}
		return `{"data":[` + strings.Join(items, ",") + `]}`
	}
	return newAppResolutionTestClient(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appStoreVersions":
			return versionMetadataCopyTestResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"ver-source","attributes":{"versionString":"1.0","platform":"IOS"}}]}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/ver-source/appStoreVersionLocalizations":
			return versionMetadataCopyTestResponse(http.StatusOK, localizations("src")), nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/ver-new/appStoreVersionLocalizations":
			return versionMetadataCopyTestResponse(http.StatusOK, localizations("dst")), nil
		case req.Method == http.MethodPatch:
			return patch(req), nil
		}
		t.Errorf("unexpected request %s %s", req.Method, req.URL)
		return versionMetadataCopyTestResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`), nil
	})
}

func versionMetadataCopyTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func copyVersionMetadataTestOptions() VersionMetadataCopyOptions {
	return VersionMetadataCopyOptions{
		AppID:                "app-1",
		Platform:             "IOS",
		SourceVersion:        "1.0",
		DestinationVersionID: "ver-new",
		SelectedFields:       []string{"description"},
	}
}

func TestCopyVersionMetadataFromSourceBoundsConcurrentLocaleWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const locales = 10
		var inFlight, maxInFlight, patches atomic.Int32
		client := newVersionMetadataCopyTestClient(t, locales, func(*http.Request) *http.Response {
			current := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				seen := maxInFlight.Load()
				if current <= seen || maxInFlight.CompareAndSwap(seen, current) {
					break
				}
			}
			patches.Add(1)
			time.Sleep(time.Second)
			return versionMetadataCopyTestResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"x","attributes":{}}}`)
		})

		summary, err := CopyVersionMetadataFromSource(context.Background(), client, copyVersionMetadataTestOptions())
		if err != nil {
			t.Fatalf("CopyVersionMetadataFromSource() error = %v", err)
		}
		if summary.CopiedLocales != locales || patches.Load() != locales {
			t.Fatalf("copied %d locales with %d PATCHes, want %d", summary.CopiedLocales, patches.Load(), locales)
		}
		if got := maxInFlight.Load(); got != versionMetadataCopyConcurrency {
			t.Fatalf("max concurrent PATCHes = %d, want %d", got, versionMetadataCopyConcurrency)
		}
	})
}

func TestCopyVersionMetadataFromSourceFailureKeepsEarlierLocalesWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		patched := map[string]bool{}
		client := newVersionMetadataCopyTestClient(t, 6, func(req *http.Request) *http.Response {
			id := strings.TrimPrefix(req.URL.Path, "/v1/appStoreVersionLocalizations/")
			mu.Lock()
			patched[id] = true
			mu.Unlock()
			if id == "dst-1" || id == "dst-3" {
				// Fail only after the whole first batch has started.
				time.Sleep(time.Millisecond)
				return versionMetadataCopyTestResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"description is invalid"}]}`)
			}
			time.Sleep(time.Second)
			return versionMetadataCopyTestResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"`+id+`","attributes":{}}}`)
		})

		_, err := CopyVersionMetadataFromSource(context.Background(), client, copyVersionMetadataTestOptions())
		if err == nil || !strings.Contains(err.Error(), `locale "l1"`) || !strings.Contains(err.Error(), `locale "l3"`) {
			t.Fatalf("CopyVersionMetadataFromSource() error = %v, want failures for locales l1 and l3", err)
		}
		if !strings.Contains(err.Error(), `did not attempt locales "l4", "l5"`) {
			t.Fatalf("CopyVersionMetadataFromSource() error = %v, want the unattempted locales l4 and l5 named", err)
		}
		want := map[string]bool{"dst-0": true, "dst-1": true, "dst-2": true, "dst-3": true}
		if !maps.Equal(patched, want) {
			t.Fatalf("patched = %v, want %v: the first batch finishes and nothing starts after a failure", patched, want)
		}
	})
}
