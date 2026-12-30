package cmdtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

type previewVersionFake struct {
	t        *testing.T
	existing map[string]int // previews already in a locale's set
	refuse   string         // locale whose reservations are refused
	fail     string         // locale whose videos fail processing

	mu       sync.Mutex
	requests []string // writes and processing checks, in order
}

func (f *previewVersionFake) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const version = `{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}`
	path := req.URL.Path
	parts := strings.Split(strings.Trim(path, "/"), "/")
	id := parts[min(2, len(parts)-1)]
	if req.Method != http.MethodGet || strings.HasPrefix(path, "/v1/appPreviews/") {
		f.requests = append(f.requests, req.Method+" "+path)
	}
	preview := func(id, state string) string {
		return fmt.Sprintf(`{"type":"appPreviews","id":%q,"attributes":{"fileName":"old.mov","assetDeliveryState":{"state":%q}}}`, id, state)
	}
	switch {
	case path == "/v1/apps/123456789/appStoreVersions":
		return statusJSONResponse(`{"data":[` + version + `]}`), nil
	case path == "/v1/appStoreVersions/version-1":
		return statusJSONResponse(`{"data":` + version + `}`), nil
	case strings.HasSuffix(path, "/appStoreVersionLocalizations"):
		var items []string
		for _, locale := range []string{"de-DE", "en-US", "es-ES", "fr-FR", "it", "ja"} {
			items = append(items, fmt.Sprintf(`{"type":"appStoreVersionLocalizations","id":"loc-%s","attributes":{"locale":%q}}`, locale, locale))
		}
		return statusJSONResponse(`{"data":[` + strings.Join(items, ",") + `]}`), nil
	case strings.HasSuffix(path, "/appPreviewSets"):
		return statusJSONResponse(fmt.Sprintf(`{"data":[{"type":"appPreviewSets","id":"set-%s","attributes":{"previewType":"IPHONE_67"}}]}`, strings.TrimPrefix(id, "loc-"))), nil
	case strings.HasSuffix(path, "/appPreviews") && req.Method == http.MethodGet:
		var items []string
		for i := range f.existing[strings.TrimPrefix(id, "set-")] {
			items = append(items, preview(fmt.Sprintf("old-%s-%d", strings.TrimPrefix(id, "set-"), i), "COMPLETE"))
		}
		return statusJSONResponse(`{"data":[` + strings.Join(items, ",") + `]}`), nil
	case path == "/v1/appPreviews":
		body, _ := io.ReadAll(req.Body)
		_, rest, _ := strings.Cut(string(body), `"id":"set-`)
		locale, _, _ := strings.Cut(rest, `"`)
		if locale == f.refuse {
			return jsonHTTPResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR","title":"refused","detail":"refused"}]}`), nil
		}
		return statusJSONResponse(fmt.Sprintf(`{"data":{"type":"appPreviews","id":"new-%s","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/new-%s","length":%d,"offset":0}]}}}`, locale, locale, len("preview-bytes-intro.mov"))), nil
	case req.URL.Host == "upload.example":
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	case req.Method == http.MethodPatch && strings.HasPrefix(path, "/v1/appPreviews/"):
		return statusJSONResponse(`{"data":` + preview(id, "UPLOAD_COMPLETE") + `}`), nil
	case req.Method == http.MethodGet && strings.HasPrefix(path, "/v1/appPreviews/"):
		state := "COMPLETE"
		if id == "new-"+f.fail {
			state = "FAILED"
		}
		return statusJSONResponse(`{"data":` + preview(id, state) + `}`), nil
	case req.Method == http.MethodDelete || req.Method == http.MethodPatch:
		return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	}
	f.t.Errorf("unexpected request %s %s", req.Method, req.URL)
	return jsonHTTPResponse(http.StatusNotFound, apiErrorJSONForStatus(http.StatusNotFound)), nil
}

func (f *previewVersionFake) upload(t *testing.T, args ...string) (receipt previewVersionReceipt, stderr string, err error) {
	t.Helper()
	setupAuth(t)
	dir := t.TempDir()
	for _, locale := range []string{"de-DE", "en-US", "es-ES", "fr-FR", "it", "ja"} {
		if err := os.Mkdir(filepath.Join(dir, locale), 0o755); err != nil {
			t.Fatal(err)
		}
		writePreviewFile(t, filepath.Join(dir, locale, "intro.mov"))
	}
	originalTransport := http.DefaultTransport // file transfers use it
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = f
	args = append([]string{"video-previews", "upload", "--app", "123456789", "--version", "1.2.3", "--path", dir, "--device-type", "IPHONE_67", "--output", "json"}, args...)
	stdout, stderr, err := runRootWithHTTPTransport(t, stubClient(t, f), f, args...)
	if stdout != "" {
		if decodeErr := json.Unmarshal([]byte(stdout), &receipt); decodeErr != nil {
			t.Fatalf("decode receipt: %v\nstdout=%s", decodeErr, stdout)
		}
	}
	return receipt, stderr, err
}

type previewVersionReceipt struct {
	VersionID, PreviewType string
	Localizations          []struct {
		Locale, SetID, Error             string
		Total, Uploaded, Skipped, Failed int
		Results                          []struct{ AssetID, State string }
		Failures                         []struct{ FailedPhase string }
	}
}

// A version upload must put the files of every language on App Store Connect
// before it waits for any of them, keep going when one language fails, report
// every language, and delete a replaced preview only once its successor is ready.
func TestVideoPreviewsUploadVersionReportsEveryLanguage(t *testing.T) {
	fake := &previewVersionFake{t: t, existing: map[string]int{"en-US": 1, "de-DE": 1, "it": 1}, refuse: "de-DE", fail: "it"}
	receipt, stderr, err := fake.upload(t, "--replace", "--confirm")
	if err == nil || !strings.Contains(stderr, "upload locale de-DE") || !strings.Contains(stderr, "upload locale it") {
		t.Fatalf("err = %v, stderr = %q, want both failed languages", err, stderr)
	}
	if receipt.VersionID != "version-1" || receipt.PreviewType != "IPHONE_67" || len(receipt.Localizations) != 6 {
		t.Fatalf("receipt = %+v", receipt)
	}
	for _, item := range receipt.Localizations {
		switch item.Locale {
		case "de-DE":
			if item.Error == "" || item.Failed != 1 || len(item.Failures) != 1 || item.Failures[0].FailedPhase != "reserve" {
				t.Errorf("de-DE = %+v, want a failed reservation", item)
			}
		case "it":
			if item.Error == "" || item.Failed != 1 || len(item.Results) != 1 || item.Results[0].State != "rolled-back" {
				t.Errorf("it = %+v, want a failed video that was rolled back", item)
			}
		default:
			if item.Error != "" || item.Uploaded != 1 || item.Results[0].State != "COMPLETE" || item.SetID != "set-"+item.Locale {
				t.Errorf("%s = %+v, want one uploaded preview", item.Locale, item)
			}
		}
	}

	firstWait, lastCommit := len(fake.requests), -1
	for i, request := range fake.requests {
		if strings.HasPrefix(request, "GET ") {
			firstWait = min(firstWait, i)
		}
		if strings.HasPrefix(request, "PATCH /v1/appPreviews/") {
			lastCommit = i
		}
	}
	if firstWait < lastCommit {
		t.Errorf("waited for processing before every language was uploaded:\n%s", strings.Join(fake.requests, "\n"))
	}
	if ready, deleted := slices.Index(fake.requests, "GET /v1/appPreviews/new-en-US"), slices.Index(fake.requests, "DELETE /v1/appPreviews/old-en-US-0"); deleted < ready {
		t.Errorf("replaced preview deleted at %d, new one ready at %d", deleted, ready)
	}
	for _, kept := range []string{"old-de-DE-0", "old-it-0"} {
		if slices.Contains(fake.requests, "DELETE /v1/appPreviews/"+kept) {
			t.Errorf("deleted %s although its replacement failed", kept)
		}
	}
}

func TestVideoPreviewsUploadVersionChangesNothingWithoutAPlanForEveryLanguage(t *testing.T) {
	fake := &previewVersionFake{t: t, existing: map[string]int{"fr-FR": 3}}
	receipt, _, err := fake.upload(t)
	if err == nil || !strings.Contains(err.Error(), "upload locale fr-FR") {
		t.Fatalf("err = %v, want the full fr-FR set", err)
	}
	if len(receipt.Localizations) != 6 || receipt.Localizations[3].Error == "" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if len(fake.requests) != 0 {
		t.Fatalf("changed App Store Connect: %v", fake.requests)
	}
}

func TestVideoPreviewsUploadVersionFlags(t *testing.T) {
	nested := t.TempDir()
	if err := os.MkdirAll(filepath.Join(nested, "en-US", "ipad"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePreviewFile(t, filepath.Join(nested, "en-US", "iphone.mov"))
	writePreviewFile(t, filepath.Join(nested, "en-US", "ipad", "ipad.mov"))
	for name, test := range map[string]struct {
		args []string
		want string
	}{
		"one localization and a version": {[]string{"--version-localization", "LOC", "--app", "1", "--version", "1.0"}, "--version-localization cannot be combined with --app"},
		"no version":                     {[]string{"--app", "1"}, "--version or --version-id is required with --app"},
		"several locales":                {[]string{"--app", "1", "--version", "1.0", "--locale", "en-US,de-DE"}, "--locale accepts exactly one locale"},
		"asset library":                  {[]string{"--app", "1", "--version", "1.0", "--asset-library"}, "--asset-library requires --version-localization"},
		"unconfirmed replacement":        {[]string{"--app", "1", "--version", "1.0", "--replace"}, "--confirm is required to delete existing previews with --replace"},
		"replacement by bundle ID":       {[]string{"--app", "com.example.app", "--version", "1.0", "--replace", "--confirm"}, "--replace requires a canonical numeric app ID"},
		"videos of an unknown device":    {[]string{"--app", "1", "--version", "1.0"}, "asc cannot tell which device type it is for"},
	} {
		t.Run(name, func(t *testing.T) {
			setupAuth(t)
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Errorf("unexpected request %s %s", req.Method, req.URL)
				return jsonResponse(http.StatusNotFound, "")
			})
			args := append([]string{"video-previews", "upload", "--path", nested, "--device-type", "IPHONE_67"}, test.args...)
			_, stderr, err := runRootWithHTTPTransport(t, stubClient(t, rt), rt, args...)
			if err == nil || !strings.Contains(stderr+err.Error(), test.want) {
				t.Fatalf("err = %v, stderr = %q, want %q", err, stderr, test.want)
			}
		})
	}
}
