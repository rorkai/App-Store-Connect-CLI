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
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func writeTestNotesDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// testNotesDirFake is an app with one VALID build, build-1, and one external
// group. It keeps the saved notes and the order of the writes, and refuses the
// languages in refuse. The answers for the languages in lost are cut off; the
// notes were saved when the value is true.
type testNotesDirFake struct {
	refuse  map[string]bool
	lost    map[string]bool
	noApp   map[string]bool // languages the app lacks and cannot get: that answer is cut off
	notes   map[string]string
	writes  []string
	uploads int
}

func (f *testNotesDirFake) RoundTrip(req *http.Request) (*http.Response, error) {
	switch req.Method + " " + req.URL.Path {
	case "GET /v1/apps/123456789":
		return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
	case "POST /v1/buildUploads":
		f.uploads++
		return jsonResponse(http.StatusCreated, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
	case "POST /v1/buildUploadFiles":
		return jsonResponse(http.StatusCreated, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0}]}}}`)
	case "PUT /part-1":
		return jsonResponse(http.StatusOK, "")
	case "PATCH /v1/buildUploadFiles/file-1":
		return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
	case "GET /v1/buildUploads/upload-1":
		return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`)
	case "GET /v1/builds/build-1/app":
		return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789"}}`)
	case "GET /v1/builds/build-1":
		return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`)
	case "GET /v1/builds/build-1/preReleaseVersion":
		return jsonResponse(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.0.0","platform":"IOS"}}}`)
	case "GET /v1/apps/123456789/betaGroups":
		return jsonResponse(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false}}]}`)
	case "GET /v1/betaGroups/group-1/relationships/builds":
		return jsonResponse(http.StatusOK, `{"data":[]}`)
	case "POST /v1/betaAppLocalizations":
		return jsonResponse(http.StatusCreated, `{"data":`)
	case "GET /v1/betaAppLocalizations":
		if f.noApp[req.URL.Query().Get("filter[locale]")] {
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		}
		return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"betaAppLocalizations","id":"bal-1","attributes":{"locale":%q}}]}`, req.URL.Query().Get("filter[locale]")))
	case "GET /v1/builds/build-1/betaBuildLocalizations":
		data := []string{}
		for locale, notes := range f.notes {
			data = append(data, fmt.Sprintf(`{"type":"betaBuildLocalizations","id":"notes-%s","attributes":{"locale":%q,"whatsNew":%q}}`, locale, locale, notes))
		}
		return jsonResponse(http.StatusOK, `{"data":[`+strings.Join(data, ",")+`]}`)
	case "POST /v1/betaBuildLocalizations":
		var body asc.BetaBuildLocalizationCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		locale, notes := body.Data.Attributes.Locale, *body.Data.Attributes.WhatsNew
		if f.refuse[locale] {
			return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"The provided entity has an invalid attribute","detail":"Refused"}]}`)
		}
		if saved, lost := f.lost[locale]; lost {
			if saved {
				f.notes[locale] = notes
			}
			return jsonResponse(http.StatusCreated, `{"data":`)
		}
		f.notes[locale] = notes
		f.writes = append(f.writes, "notes "+locale)
		return jsonResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"betaBuildLocalizations","id":"notes-%s","attributes":{"locale":%q,"whatsNew":%q}}}`, locale, locale, notes))
	case "POST /v1/builds/build-1/relationships/betaGroups":
		_, _ = io.Copy(io.Discard, req.Body)
		f.writes = append(f.writes, "group")
		return jsonResponse(http.StatusNoContent, "")
	}
	return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL)
}

func TestPublishTestflightFromDirSavesEveryLanguageBeforeGroups(t *testing.T) {
	dir := writeTestNotesDir(t, map[string]string{
		"en-US.txt": "\ufeffTry the new editor\r\nand sharing\r\n",
		"de-DE.txt": "Neuer Editor",
		"fr-FR.txt": "Nouvel éditeur",
		"it.txt":    "Nuovo editor",
		"ja.txt":    "新しいエディタ",
		"README.md": "not notes",
	})
	fake := &testNotesDirFake{refuse: map[string]bool{"en-US": true}, lost: map[string]bool{"fr-FR": false, "it": true}, notes: map[string]string{}}
	args := []string{"publish", "testflight", "--app", "123456789", "--build-id", "build-1", "--group", "group-1", "--from-dir", dir, "--output", "json"}

	stdout, stderr, code := runWithDeps(t, stubClient(t, fake), args...)
	if want := []string{"notes de-DE", "notes ja"}; code == 0 || !slices.Equal(fake.writes, want) {
		t.Fatalf("exit %d, writes %v, want a failure after %v and no group", code, fake.writes, want)
	}
	if !strings.Contains(stderr, "Not saved: en-US. Sent, but App Store Connect's answer was lost: fr-FR. Saved: de-DE, it, ja.") {
		t.Fatalf("stderr = %q, want the saved and the failed languages", stderr)
	}
	var receipt asc.TestFlightPublishResult
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("decode receipt: %v; stdout %q", err, stdout)
	}
	if !slices.Equal(receipt.SavedTestNotesLocales, []string{"de-DE", "it", "ja"}) || !slices.Equal(receipt.FailedTestNotesLocales, []string{"en-US"}) || !slices.Equal(receipt.UnconfirmedTestNotesLocales, []string{"fr-FR"}) {
		t.Fatalf("receipt = %+v, want every language's outcome", receipt)
	}

	fake.refuse, fake.lost, fake.writes = nil, nil, nil
	_, stderr, code = runWithDeps(t, stubClient(t, fake), args...)
	if want := []string{"notes en-US", "notes fr-FR", "group"}; code != 0 || !slices.Equal(fake.writes, want) {
		t.Fatalf("rerun: exit %d, writes %v, want %v; stderr %q", code, fake.writes, want, stderr)
	}
	if got := fake.notes["en-US"]; got != "Try the new editor\nand sharing" {
		t.Fatalf("en-US notes = %q", got)
	}
}

func TestTestNotesFromDirReceiptFollowsTheNotesWrite(t *testing.T) {
	dir := writeTestNotesDir(t, map[string]string{"de-DE.txt": "Probieren", "en-US.txt": "Try it", "fr-FR.txt": "Essayez"})
	fake := &testNotesDirFake{refuse: map[string]bool{"en-US": true}, lost: map[string]bool{"de-DE": true}, noApp: map[string]bool{"fr-FR": true}, notes: map[string]string{}}
	stdout, stderr, code := runWithDeps(t, stubClient(t, fake), "publish", "testflight", "--app", "123456789", "--build-id", "build-1", "--group", "group-1", "--from-dir", dir, "--output", "json")
	var receipt asc.TestFlightPublishResult
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("decode receipt: %v; stdout %q, stderr %q", err, stdout, stderr)
	}
	if code == 0 || receipt.Status != "partial" || !slices.Equal(receipt.SavedTestNotesLocales, []string{"de-DE"}) {
		t.Fatalf("exit %d, receipt %+v, want a partial result for the confirmed language", code, receipt)
	}
	if !slices.Equal(receipt.FailedTestNotesLocales, []string{"en-US", "fr-FR"}) || len(receipt.UnconfirmedTestNotesLocales) != 0 {
		t.Fatalf("receipt %+v, want fr-FR failed because its notes were never sent", receipt)
	}
}

func TestBuildsUploadFromDirFailureContinuesWithoutSecondUpload(t *testing.T) {
	dir := writeTestNotesDir(t, map[string]string{"en-US.txt": "Try it", "de-DE.txt": "Probieren"})
	fake := &testNotesDirFake{refuse: map[string]bool{"de-DE": true}, notes: map[string]string{}}
	asctest.SwapDefaultTransport(t, fake)
	client := stubClient(t, fake)

	_, stderr, code := runWithDeps(t, client, "builds", "upload", "--app", "123456789",
		"--ipa", writeBuildUploadIPA(t, "com.example.demo"), "--version", "1.0.0", "--build-number", "42", "--from-dir", dir, "--poll-interval", "1ms")
	if code == 0 || !strings.Contains(stderr, "Not saved: de-DE. Saved: en-US.") ||
		!strings.Contains(stderr, "asc builds test-notes create --build-id") {
		t.Fatalf("exit %d, stderr %q, want the languages and the notes-only command", code, stderr)
	}

	create := func() (receipt asc.TestNotesSaveResult, code int) {
		t.Helper()
		stdout, stderr, code := runWithDeps(t, client, "builds", "test-notes", "create", "--build-id", "build-1", "--from-dir", dir, "--output", "json")
		if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
			t.Fatalf("decode receipt: %v; stdout %q, stderr %q", err, stdout, stderr)
		}
		return receipt, code
	}
	if receipt, code := create(); code == 0 || receipt.BuildID != "build-1" || !slices.Equal(receipt.SavedLocales, []string{"en-US"}) || !slices.Equal(receipt.FailedLocales, []string{"de-DE"}) {
		t.Fatalf("exit %d, receipt %+v, want a failure that lists every language", code, receipt)
	}
	fake.refuse = nil
	if receipt, code := create(); code != 0 || !slices.Equal(receipt.SavedLocales, []string{"de-DE", "en-US"}) || len(receipt.FailedLocales) != 0 {
		t.Fatalf("exit %d, receipt %+v, want every language saved", code, receipt)
	}
	if want := []string{"notes en-US", "notes de-DE"}; fake.uploads != 1 || !slices.Equal(fake.writes, want) {
		t.Fatalf("uploads %d, writes %v, want 1 and %v", fake.uploads, fake.writes, want)
	}
}

func TestTestNotesFromDirChecksEveryFileBeforeAnyRequest(t *testing.T) {
	bad := writeTestNotesDir(t, map[string]string{
		"en-US.txt": "Fine",
		"en_US.txt": "Same language",
		"xx-YY.txt": "Unknown language",
		"fr-FR.txt": " \n",
		"it.txt":    "\xff\xfe",
		"ja.txt":    strings.Repeat("あ", 4001),
	})
	upload := []string{"builds", "upload", "--app", "123456789", "--ipa", writeBuildUploadIPA(t, "com.example.demo")}
	publish := []string{"publish", "testflight", "--app", "123456789", "--build-id", "build-1", "--group", "group-1"}
	create := []string{"builds", "test-notes", "create", "--build-id", "build-1"}
	problems := []string{`"en_US.txt": en-US is already in "en-US.txt"`, `"xx-YY.txt": unsupported locale`, `"fr-FR.txt": the file is empty`, `"it.txt": the file is not UTF-8 text`, `"ja.txt": the notes have 4001 characters, and the limit is 4000`}
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"upload with bad files", append(slices.Clone(upload), "--from-dir", bad), problems},
		{"publish with bad files", append(slices.Clone(publish), "--from-dir", bad), problems},
		{"no notes", append(slices.Clone(publish), "--from-dir", t.TempDir()), []string{"has no What to Test notes"}},
		{"upload with --locale", append(slices.Clone(upload), "--from-dir", bad, "--locale", "en-US"), []string{"--from-dir cannot be used with --test-notes or --locale"}},
		{"publish with --test-notes", append(slices.Clone(publish), "--from-dir", bad, "--test-notes", "Hi"), []string{"--from-dir cannot be used with --test-notes or --locale"}},
		{"create with --whats-new", append(slices.Clone(create), "--from-dir", bad, "--whats-new", "Hi"), []string{"--from-dir cannot be used with --locale or --whats-new"}},
		{"create with --from and --locale", append(slices.Clone(create), "--from", "build-0", "--locale", "en-US"), []string{"--from cannot be used with --locale, --whats-new, or --from-dir"}},
		{"create with --dry-run alone", append(slices.Clone(create), "--dry-run", "--locale", "en-US", "--whats-new", "Hi"), []string{"--overwrite and --dry-run need --from"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := func() (*asc.Client, error) {
				t.Error("the client was used before the notes were checked")
				return nil, fmt.Errorf("no client")
			}
			_, stderr, code := runWithDeps(t, client, tc.args...)
			if code != 2 {
				t.Errorf("exit %d, want 2", code)
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr = %q, want %q", stderr, want)
				}
			}
		})
	}
}

func TestTestNotesFromBuildKeepsExistingLanguagesUnlessOverwrite(t *testing.T) {
	fake := &testNotesDirFake{notes: map[string]string{"en-US": "", "de-DE": "Eigener Text", "it": "Uguale"}}
	client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-0/betaBuildLocalizations" {
			return jsonResponse(http.StatusOK, `{"data":[
				{"type":"betaBuildLocalizations","id":"old-en","attributes":{"locale":"en-US","whatsNew":"Try it"}},
				{"type":"betaBuildLocalizations","id":"old-de","attributes":{"locale":"de-DE","whatsNew":"Probieren"}},
				{"type":"betaBuildLocalizations","id":"old-it","attributes":{"locale":"it","whatsNew":"Uguale"}},
				{"type":"betaBuildLocalizations","id":"old-fr","attributes":{"locale":"fr-FR","whatsNew":"Essayez"}},
				{"type":"betaBuildLocalizations","id":"old-ja","attributes":{"locale":"ja","whatsNew":null}}]}`)
		}
		if locale, ok := strings.CutPrefix(req.URL.Path, "/v1/betaBuildLocalizations/notes-"); ok && req.Method == http.MethodPatch {
			var body asc.BetaBuildLocalizationUpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				return nil, err
			}
			fake.notes[locale] = *body.Data.Attributes.WhatsNew
			fake.writes = append(fake.writes, "notes "+locale)
			return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"betaBuildLocalizations","id":"notes-%s","attributes":{"locale":%q}}}`, locale, locale))
		}
		return fake.RoundTrip(req)
	}))
	for _, step := range []struct {
		flags   []string
		actions string
		writes  []string
	}{
		{[]string{"--dry-run"}, "de-DE=kept en-US=would-save fr-FR=would-save it=unchanged", nil},
		{nil, "de-DE=kept en-US=saved fr-FR=saved it=unchanged", []string{"notes en-US", "notes fr-FR"}},
		{[]string{"--overwrite", "--dry-run"}, "de-DE=would-replace en-US=unchanged fr-FR=unchanged it=unchanged", nil},
		{[]string{"--overwrite"}, "de-DE=replaced en-US=unchanged fr-FR=unchanged it=unchanged", []string{"notes de-DE"}},
	} {
		fake.writes = nil
		args := append([]string{"builds", "test-notes", "create", "--build-id", "build-1", "--from", "build-0", "--output", "json"}, step.flags...)
		stdout, stderr, code := runWithDeps(t, client, args...)
		var receipt asc.TestNotesCopyResult
		if err := json.Unmarshal([]byte(stdout), &receipt); err != nil || code != 0 {
			t.Fatalf("%v: exit %d, %v; stdout %q, stderr %q", step.flags, code, err, stdout, stderr)
		}
		var actions []string
		for _, item := range receipt.Locales {
			actions = append(actions, item.Locale+"="+item.Action)
		}
		if got := strings.Join(actions, " "); got != step.actions || !slices.Equal(fake.writes, step.writes) {
			t.Errorf("%v: actions %q, writes %v, want %q and %v", step.flags, got, fake.writes, step.actions, step.writes)
		}
	}
	if want := "Probieren"; fake.notes["de-DE"] != want || fake.notes["en-US"] != "Try it" {
		t.Errorf("notes = %v, want the source build's text", fake.notes)
	}
}

func TestTestNotesFromBuildKeepsNotesAddedAfterThePlan(t *testing.T) {
	fake := &testNotesDirFake{notes: map[string]string{}}
	client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/builds/build-0/betaBuildLocalizations":
			return jsonResponse(http.StatusOK, `{"data":[{"type":"betaBuildLocalizations","id":"old-en","attributes":{"locale":"en-US","whatsNew":"Try it"}}]}`)
		case "GET /v1/betaAppLocalizations":
			fake.notes["en-US"] = "Written meanwhile"
		}
		return fake.RoundTrip(req)
	}))
	stdout, stderr, code := runWithDeps(t, client, "builds", "test-notes", "create", "--build-id", "build-1", "--from", "build-0", "--output", "json")
	if code == 0 || !strings.Contains(stdout, `"action":"failed"`) || !strings.Contains(stderr, "they were kept") || fake.notes["en-US"] != "Written meanwhile" {
		t.Fatalf("exit %d, stdout %q, stderr %q, notes %v, want the newer notes kept", code, stdout, stderr, fake.notes)
	}
}
