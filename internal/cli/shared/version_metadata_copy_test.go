package shared

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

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
