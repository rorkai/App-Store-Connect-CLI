package cmdtest

import (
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
	"testing"
)

type previewVersionFake struct {
	t         *testing.T
	sets      map[string][]string // the previews of each locale's set, in order
	refuse    string              // locale whose reservations are refused
	fail      string              // locale whose videos fail processing
	noOrder   string              // locale whose preview order cannot be read
	onSetRead func(dir string)    // called once, before the first set is returned
	dir       string

	mu       sync.Mutex
	requests []string // writes and processing checks, in order
}

func (f *previewVersionFake) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const version = `{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}}}}`
	path := req.URL.Path
	id := strings.Split(path, "/")[min(3, strings.Count(path, "/"))]
	locale := strings.TrimPrefix(id, "set-")
	if req.Method != http.MethodGet || strings.HasPrefix(path, "/v1/appPreviews/") {
		f.requests = append(f.requests, req.Method+" "+path)
	}
	preview := func(id, state string) string {
		return fmt.Sprintf(`{"type":"appPreviews","id":%q,"attributes":{"fileName":"old.mov","assetDeliveryState":{"state":%q},"videoDeliveryState":{"state":%q}}}`, id, state, state)
	}
	list := func(item func(string) string) (*http.Response, error) {
		var items []string
		for _, id := range f.sets[locale] {
			items = append(items, item(id))
		}
		return statusJSONResponse(`{"data":[` + strings.Join(items, ",") + `]}`), nil
	}
	refused := func() (*http.Response, error) {
		return jsonHTTPResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR","title":"refused","detail":"refused"}]}`), nil
	}
	noContent := &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}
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
		if f.onSetRead != nil {
			f.onSetRead(f.dir)
			f.onSetRead = nil
		}
		return statusJSONResponse(fmt.Sprintf(`{"data":[{"type":"appPreviewSets","id":"set-%s","attributes":{"previewType":"IPHONE_67"}}]}`, strings.TrimPrefix(id, "loc-"))), nil
	case strings.HasSuffix(path, "/relationships/appPreviews") && req.Method == http.MethodGet:
		if locale == f.noOrder {
			return refused()
		}
		return list(func(id string) string { return fmt.Sprintf(`{"type":"appPreviews","id":%q}`, id) })
	case strings.HasSuffix(path, "/relationships/appPreviews") && req.Method == http.MethodPatch:
		var body struct{ Data []struct{ ID string } }
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			f.t.Errorf("decode order: %v", err)
		}
		var order []string
		for _, item := range body.Data {
			order = append(order, item.ID)
		}
		if !slices.Equal(slices.Sorted(slices.Values(order)), slices.Sorted(slices.Values(f.sets[locale]))) {
			f.t.Errorf("order of %s = %v, but the set has %v", locale, order, f.sets[locale])
		}
		f.sets[locale] = order
		return noContent, nil
	case strings.HasSuffix(path, "/appPreviews") && strings.HasPrefix(path, "/v1/appPreviewSets/"):
		return list(func(id string) string { return preview(id, "COMPLETE") })
	case path == "/v1/appPreviews":
		body, _ := io.ReadAll(req.Body)
		_, rest, _ := strings.Cut(string(body), `"id":"set-`)
		locale, _, _ := strings.Cut(rest, `"`)
		if locale == f.refuse || len(f.sets[locale]) >= 3 {
			return refused()
		}
		f.sets[locale] = append(f.sets[locale], "new-"+locale)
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
	case req.Method == http.MethodDelete && strings.HasPrefix(path, "/v1/appPreviews/"):
		for locale := range f.sets {
			f.sets[locale] = slices.DeleteFunc(f.sets[locale], func(other string) bool { return other == id })
		}
		return noContent, nil
	}
	f.t.Errorf("unexpected request %s %s", req.Method, req.URL)
	return jsonHTTPResponse(http.StatusNotFound, apiErrorJSONForStatus(http.StatusNotFound)), nil
}

func (f *previewVersionFake) upload(t *testing.T, args ...string) (receipt previewVersionReceipt, stderr string, err error) {
	t.Helper()
	setupAuth(t)
	if f.sets == nil {
		f.sets = map[string][]string{}
	}
	dir := t.TempDir()
	f.dir = dir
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
	fake := &previewVersionFake{t: t, sets: map[string][]string{"en-US": {"old-en"}, "de-DE": {"old-de"}, "it": {"old-it"}, "ja": {"old-1", "old-2", "old-3"}}, refuse: "de-DE", fail: "it"}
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
		if strings.HasPrefix(request, "PATCH /v1/appPreviews/") && request != "PATCH /v1/appPreviews/new-ja" { // a full set waits for its free slot
			lastCommit = i
		}
	}
	if firstWait < lastCommit {
		t.Errorf("waited for processing before every language was uploaded:\n%s", strings.Join(fake.requests, "\n"))
	}
	if ready, deleted := slices.Index(fake.requests, "GET /v1/appPreviews/new-en-US"), slices.Index(fake.requests, "DELETE /v1/appPreviews/old-en"); deleted < ready {
		t.Errorf("replaced preview deleted at %d, new one ready at %d", deleted, ready)
	}
	for locale, want := range map[string][]string{"en-US": {"new-en-US"}, "de-DE": {"old-de"}, "it": {"old-it"}, "ja": {"new-ja"}, "fr-FR": {"new-fr-FR"}} {
		if !slices.Equal(fake.sets[locale], want) {
			t.Errorf("%s set = %v, want %v", locale, fake.sets[locale], want)
		}
	}
	if !strings.Contains(stderr, "--locale LOCALE") {
		t.Errorf("stderr = %q, want advice to rerun a failed language alone", stderr)
	}
}

// Whatever stops one language must be found before any language is changed.
func TestVideoPreviewsUploadVersionChangesNothingWithoutAPlanForEveryLanguage(t *testing.T) {
	full := func() map[string][]string { return map[string][]string{"fr-FR": {"old-1", "old-2", "old-3"}} }
	for name, test := range map[string]struct {
		fake *previewVersionFake
		args []string
	}{
		"full set":                       {&previewVersionFake{t: t, sets: full()}, nil},
		"unreadable order of a full set": {&previewVersionFake{t: t, sets: full(), noOrder: "fr-FR"}, []string{"--replace", "--confirm"}},
		"unreadable order in a dry run":  {&previewVersionFake{t: t, sets: full(), noOrder: "fr-FR"}, []string{"--replace", "--dry-run"}},
	} {
		t.Run(name, func(t *testing.T) {
			receipt, _, err := test.fake.upload(t, test.args...)
			if err == nil || !strings.Contains(err.Error(), "upload locale fr-FR") {
				t.Fatalf("err = %v, want the fr-FR set", err)
			}
			if len(receipt.Localizations) != 6 || receipt.Localizations[3].Error == "" {
				t.Fatalf("receipt = %+v", receipt)
			}
			if len(test.fake.requests) != 0 {
				t.Fatalf("changed App Store Connect: %v", test.fake.requests)
			}
		})
	}
}

// A locale folder replaced by a link after the files were checked must not send
// a file from outside --path.
func TestVideoPreviewsUploadVersionStaysInsidePath(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "en-US")
	fake := &previewVersionFake{t: t, onSetRead: func(dir string) {
		if err := errors.Join(os.Rename(filepath.Join(dir, "en-US"), outside), os.Symlink(outside, filepath.Join(dir, "en-US"))); err != nil {
			t.Error(err)
		}
	}}
	if _, _, err := fake.upload(t); err == nil {
		t.Fatal("expected an error for the replaced folder")
	}
	if len(fake.sets["en-US"]) != 0 || len(fake.sets["ja"]) != 1 {
		t.Fatalf("sets = %v, want nothing for en-US and one preview for ja", fake.sets)
	}
}

// A file that is gone when its turn comes must not cost a full set a preview.
func TestVideoPreviewsUploadVersionKeepsAFullSetWhenAFileIsGone(t *testing.T) {
	fake := &previewVersionFake{t: t, sets: map[string][]string{"ja": {"old-1", "old-2", "old-3"}}, onSetRead: func(dir string) {
		if err := os.Remove(filepath.Join(dir, "ja", "intro.mov")); err != nil {
			t.Error(err)
		}
	}}
	receipt, _, err := fake.upload(t, "--replace", "--confirm")
	if err == nil || !strings.Contains(err.Error(), "upload locale ja") || !strings.Contains(err.Error(), "previews still in the set: old-1, old-2, old-3") {
		t.Fatalf("err = %v, want a failure for ja that names the kept previews", err)
	}
	if !slices.Equal(fake.sets["ja"], []string{"old-1", "old-2", "old-3"}) || !slices.Equal(fake.sets["en-US"], []string{"new-en-US"}) {
		t.Fatalf("sets = %v, want ja unchanged and en-US uploaded", fake.sets)
	}
	if ja := receipt.Localizations[len(receipt.Localizations)-1]; ja.Locale != "ja" || ja.Failed != 1 || len(ja.Failures) != 1 {
		t.Fatalf("ja = %+v, want its file reported as failed", ja)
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
		"blank locale":                   {[]string{"--app", "1", "--version", "1.0", "--locale", "", "--replace", "--confirm"}, "--locale must not be empty"},
		"only a comma in locale":         {[]string{"--app", "1", "--version", "1.0", "--locale", ","}, "--locale must not be empty"},
		"blank platform":                 {[]string{"--app", "1", "--version", "1.0", "--platform", ""}, "--platform must not be empty"},
		"blank version":                  {[]string{"--app", "1", "--version", "", "--version-id", "11111111-1111-1111-1111-111111111111"}, "--version must not be empty"},
		"blank localization ID":          {[]string{"--app", "1", "--version", "1.0", "--version-localization", ""}, "--version-localization must not be empty"},
		"locale given twice":             {[]string{"--app", "1", "--version", "1.0", "--locale", "en-US", "--locale", "de-DE"}, "--locale specified multiple times"},
		"videos of an unknown device":    {[]string{"--app", "1", "--version", "1.0"}, "asc cannot tell which device type it is for"},
	} {
		t.Run(name, func(t *testing.T) {
			setupAuth(t)
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Errorf("unexpected request %s %s", req.Method, req.URL)
				return jsonResponse(http.StatusNotFound, "")
			})
			args := append([]string{"video-previews", "upload", "--path", nested, "--device-type", "IPHONE_67"}, test.args...)
			_, stderr, code := runWithDeps(t, stubClient(t, rt), args...)
			if code == 0 || !strings.Contains(stderr, test.want) {
				t.Fatalf("exit code = %d, stderr = %q, want %q", code, stderr, test.want)
			}
		})
	}
}
