package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// capabilityRequestFixture is a synthetic page, not one captured from Apple. It
// follows the structure docs/API_NOTES.md describes, with one question of each
// kind and invented text.
func capabilityRequestFixture(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile("testdata/capability_request_form.html")
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

type capabilityRequestPart struct{ name, value, fileName string }

type capabilityRequestServer struct {
	client *Client
	page   string
	// post answers the form. other answers every further page.
	post  http.HandlerFunc
	other http.HandlerFunc
	// parts and header are what the last POST carried; posts counts them.
	posts  int
	parts  []capabilityRequestPart
	header http.Header
	closed bool // the POST asked for a connection of its own
	server *httptest.Server
}

func newCapabilityRequestServer(t *testing.T) *capabilityRequestServer {
	t.Helper()
	fake := &capabilityRequestServer{page: capabilityRequestFixture(t)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			fake.posts++
			fake.header = r.Header.Clone()
			fake.closed = r.Close
			fake.parts = nil
			reader, err := r.MultipartReader()
			if err != nil {
				t.Errorf("POST is not multipart: %v", err)
				return
			}
			for {
				part, err := reader.NextRawPart()
				if err != nil {
					break
				}
				value, _ := io.ReadAll(part)
				fileName := ""
				if strings.Contains(part.Header.Get("Content-Disposition"), "filename=") {
					fileName = part.Header.Get("Content-Type") + ":" + part.FileName()
				}
				fake.parts = append(fake.parts, capabilityRequestPart{part.FormName(), string(value), fileName})
			}
			fake.post(w, r)
		case r.URL.Path == "/contact/request/example/":
			_, _ = io.WriteString(w, fake.page)
		case fake.other != nil:
			fake.other(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	fake.server = server
	fake.client = &Client{httpClient: server.Client(), developerPortalURL: server.URL}
	return fake
}

func (fake *capabilityRequestServer) view(t *testing.T) *asc.WebCapabilityRequestForm {
	t.Helper()
	form, err := fake.client.ViewCapabilityRequestForm(context.Background(), "example")
	if err != nil {
		t.Fatalf("ViewCapabilityRequestForm() error = %v", err)
	}
	return form
}

func (fake *capabilityRequestServer) submit(t *testing.T, change func(*CapabilityRequestSubmission)) *asc.WebCapabilityRequestResult {
	t.Helper()
	submission := CapabilityRequestSubmission{Form: "example", Version: fake.view(t).Version, Answers: capabilityRequestAnswers()}
	if change != nil {
		change(&submission)
	}
	result, err := fake.client.SubmitCapabilityRequest(context.Background(), submission)
	if err != nil {
		t.Fatalf("SubmitCapabilityRequest() error = %v", err)
	}
	return result
}

func capabilityRequestAnswers() map[string][]string {
	return map[string][]string{
		"app_type": {"audio"}, "bundle_id": {"com.example.app"}, "describe": {"One\nTwo"},
		"platform[]": {"macOS"}, "on_store": {"no"}, "agree_1": {"I Confirm"}, "agree_2": {"I Confirm"},
		"app_type_other": nil,
	}
}

func TestViewCapabilityRequestForm(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	form := fake.view(t)
	origin := fake.client.developerPortalURL
	if form.Title != "Example Capability Entitlement Request" || form.SubmitLabel != "Agree" || form.Unsupported != "" || form.URL != origin+"/contact/request/example/" {
		t.Errorf("form = %+v", form)
	}
	yesNo := []asc.WebCapabilityRequestOption{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}}
	want := []asc.WebCapabilityRequestField{
		{Name: "app_type", Label: "App Type", Type: "select", Required: true, Section: "App Information", Options: []asc.WebCapabilityRequestOption{{Value: "audio", Label: "Audio"}, {Value: "other", Label: "Other"}}},
		{Name: "app_type_other", Label: "Please Specify", Type: "text", Required: true, Conditional: true, Section: "App Information"},
		{Name: "bundle_id", Label: "Bundle ID", Type: "text", Required: true, MaxLength: 20, Section: "App Information", Help: "How to find this ID (" + origin + "/help/bundle-id)"},
		{Name: "website", Label: "Provide a page that states:", Type: "url", MaxLength: 100, Section: "App Information", Help: "your policy; and\nyour contact."},
		{Name: "describe", Label: "Describe your app.", Type: "textarea", MaxLength: 2000, Section: "App Information"},
		{Name: "manager_email", Label: "Manager Email", Type: "email", Section: "App Information"},
		{Name: "platform[]", Label: "Platforms", Type: "checkbox", Multiple: true, Section: "App Information", Options: []asc.WebCapabilityRequestOption{{Value: "iOS", Label: "iOS"}, {Value: "macOS", Label: "macOS"}}},
		{Name: "on_store", Label: "Is your app on the App Store?", Type: "radio", Required: true, Section: "App Information", Options: yesNo},
		{Name: "screenshot", Label: "Upload screenshots. (optional)", Type: "file", Section: "App Information", Help: "JPG (2MB max)", Accept: []string{".jpg"}, MaxBytes: 2 << 20},
		{Name: "agree_1", Label: "Your app is an example app;", Type: "checkbox", Required: true, Section: "Terms", Help: "You agree that:", Options: []asc.WebCapabilityRequestOption{{Value: "I Confirm", Label: "Your app is an example app;"}}},
		{Name: "agree_2", Label: "Your app follows these terms.", Type: "checkbox", Required: true, Section: "Terms", Help: "You agree that:", Options: []asc.WebCapabilityRequestOption{{Value: "I Confirm", Label: "Your app follows these terms."}}},
	}
	if len(form.Fields) != len(want) {
		t.Fatalf("got %d fields, want %d: %+v", len(form.Fields), len(want), form.Fields)
	}
	for index := range want {
		if !reflect.DeepEqual(form.Fields[index], want[index]) {
			t.Errorf("field %d =\n%+v, want\n%+v", index, form.Fields[index], want[index])
		}
	}
	wantText := []string{
		"Request the Example Entitlement",
		"This entitlement is for example apps. Learn more (" + origin + "/documentation/example)",
		"Developer Information",
		"App Information",
		"Shown for some answers: Your app is not eligible.",
		"Terms",
		"You may use the entitlement only for example apps.",
	}
	if !reflect.DeepEqual(form.Text, wantText) {
		t.Errorf("text = %q, want %q", form.Text, wantText)
	}
}

func TestCapabilityRequestFormVersionFollowsOnlyWhatAPersonAnswers(t *testing.T) {
	version := func(edit ...string) string {
		page, err := parseCapabilityRequestPage("example", "https://developer.apple.com/contact/request/example/", []byte(strings.NewReplacer(edit...).Replace(capabilityRequestFixture(t))))
		if err != nil {
			t.Fatal(err)
		}
		return page.form.Version
	}
	original := version()
	if got := version("csrf-secret", "another", "contact.js?111", "contact.js?222", "Jane Doe", "John Doe", "jane@", "john@", "TEAM123456", "TEAM654321"); got != original {
		t.Error("version changed with the token, an asset or the account")
	}
	for name, edit := range map[string][]string{
		"label": {"App Type", "Kind of App"}, "option": {`value="audio"`, `value="sound"`}, "required": {`value="yes" required`, `value="yes"`},
		"limit": {`maxlength="20"`, `maxlength="30"`}, "file size": {"maximum of 2MB", "maximum of 3MB"}, "terms": {"only for example apps.", "for any app."},
		"default text": {`maxlength="20" value=""`, `maxlength="20" value="com.example"`}, "default option": {`<option value="audio">`, `<option value="audio" selected>`},
		"default box":  {`value="I Confirm" required> Your app is`, `value="I Confirm" required checked> Your app is`},
		"hidden input": {`<input type="submit"`, `<input type="hidden" name="consent" value="yes"><input type="submit"`},
	} {
		if name == "required" {
			edit = append(edit, `value="no" required`, `value="no"`)
		}
		if version(edit...) == original {
			t.Errorf("version did not change with a changed %s", name)
		}
	}
	const input = `<input type="submit" class="button" id="submit" value="Agree">`
	if version(input, `<button>Agree</button>`) == version(input, `<button>Agree to more</button>`) {
		t.Error("version did not change with the text of the button")
	}
}

func TestCapabilityRequestFormCoversTheTextAroundIt(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	view := func(before, after string) *asc.WebCapabilityRequestForm {
		fake.page = strings.NewReplacer(`<form class="legacy-form`, before+`<form class="legacy-form`, "</main>", after+"<footer><p>Links</p></footer></main>").Replace(capabilityRequestFixture(t))
		return fake.view(t)
	}
	form := view("<p>Jane Doe agrees to these terms.</p><p>December 30, 2026</p>", "<p>Terms after. Read at 10:01.</p>")
	if form.Text[0] != "[account] agrees to these terms." || form.Text[len(form.Text)-1] != "Terms after. Read at 10:01." {
		t.Errorf("text = %q", form.Text)
	}
	if again := view("<p>Jane Doe agrees to these terms.</p><p>December 31, 2026</p>", "<p>Terms after. Read at 11:59.</p>"); again.Version != form.Version {
		t.Error("version changed between two loads")
	}
	if changed := view("<p>Jane Doe agrees to these terms.</p><p>December 30, 2026</p>", "<p>Other terms after. Read at 10:01.</p>"); changed.Version == form.Version {
		t.Error("version did not change with terms after the form")
	}
}

func TestCapabilityRequestFormTextKeepsTheTeamName(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	// The name of the team is a word of the terms; \xff is not valid UTF-8.
	fake.page = strings.NewReplacer("Jane Doe - TEAM123456", "Example\xff - TEAM123456",
		`<form class="legacy-form`, "<p>Example\xff may end these terms with Jane Doe of TEAM123456.</p><form class=\"legacy-form").Replace(fake.page)
	if got, want := fake.view(t).Text[0], "Example\uFFFD may end these terms with [account] of [account]."; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

func TestSubmitCapabilityRequestSendsTheFormOnceLikeABrowser(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	fake.post = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<html><body><main><nav>Jane Doe</nav><h1>Thank you for your submission.</h1><p>We’ll review your request and contact you soon with a status update.</p></main></body></html>`)
	}
	result := fake.submit(t, nil)
	if result.Outcome != CapabilityRequestSent || result.TeamID != "TEAM123456" ||
		result.Message != "Thank you for your submission. We’ll review your request and contact you soon with a status update." {
		t.Errorf("result = %+v", result)
	}
	want := []capabilityRequestPart{
		{"contact_name", "Jane Doe", ""},
		{"contact_email", "jane@example.com", ""},
		{"contact_team_id", "TEAM123456", ""},
		{"app_type", "audio", ""},
		{"app_type_other", "", ""},
		{"bundle_id", "com.example.app", ""},
		{"website", "", ""},
		{"describe", "One\r\nTwo", ""},
		{"manager_email", "", ""},
		{"platform[]", "macOS", ""},
		{"on_store", "no", ""},
		{"screenshot", "", "application/octet-stream:"},
		{"agree_1", "I Confirm", ""},
		{"agree_2", "I Confirm", ""},
		{"token", "csrf-secret", ""},
	}
	if fake.posts != 1 || !reflect.DeepEqual(fake.parts, want) {
		t.Errorf("%d POSTs, parts =\n%q, want\n%q", fake.posts, fake.parts, want)
	}
	if !fake.closed {
		t.Error("the POST used a shared connection, on which a transport can repeat it")
	}
	origin := fake.client.developerPortalURL
	if fake.header.Get("Origin") != origin || fake.header.Get("Referer") != origin+"/contact/request/example/" {
		t.Errorf("Origin = %q, Referer = %q", fake.header.Get("Origin"), fake.header.Get("Referer"))
	}
}

func TestSubmitCapabilityRequestSendsNothing(t *testing.T) {
	tests := []struct {
		name       string
		change     func(*CapabilityRequestSubmission)
		outcome    string
		wantFields []string
	}{
		{"changed form", func(s *CapabilityRequestSubmission) { s.Version = "old" }, CapabilityRequestChanged, nil},
		{"unanswered conditional question", func(s *CapabilityRequestSubmission) { delete(s.Answers, "app_type_other") }, CapabilityRequestInvalid, []string{"app_type_other"}},
		{"unanswered conditional question in a dry run", func(s *CapabilityRequestSubmission) {
			s.DryRun, s.Answers["app_type_other"] = true, []string{""}
		}, CapabilityRequestInvalid, []string{"app_type_other"}},
		{"file for a question with a default", func(s *CapabilityRequestSubmission) {
			s.Files = []CapabilityRequestFile{{Field: "on_store", Name: "a.jpg", Data: []byte("\xff\xd8\xff")}}
			delete(s.Answers, "on_store")
		}, CapabilityRequestInvalid, []string{"on_store"}},
		{"dry run", func(s *CapabilityRequestSubmission) { s.DryRun = true }, CapabilityRequestReady, nil},
		{"dry run with a file", func(s *CapabilityRequestSubmission) {
			s.DryRun, s.Files = true, []CapabilityRequestFile{{Field: "screenshot", Name: "Map.JPG", Data: []byte("\xff\xd8\xff\xe0")}}
		}, CapabilityRequestReady, nil},
		{"wrong files", func(s *CapabilityRequestSubmission) {
			s.Answers["zzz"] = []string{"x"}
			file := CapabilityRequestFile{Field: "screenshot", Name: "a.jpg", Data: []byte("\xff\xd8\xff")}
			s.Files = []CapabilityRequestFile{file, file, {Field: "describe", Name: "a.jpg"}, {Field: "zzz"}, {Field: "agree_3"}}
		}, CapabilityRequestInvalid, []string{"describe", "screenshot", "agree_3", "zzz"}},
		{"wrong answers", func(s *CapabilityRequestSubmission) {
			s.Answers = map[string][]string{
				"app_type": {"video"}, "bundle_id": {strings.Repeat("a", 21)}, "website": {"example.com"}, "manager_email": {"nobody"},
				"platform[]": {"iOS", "iOS"}, "app_type_other": nil, "on_store": {"yes", "no"}, "screenshot": {"a.jpg"}, "agree_1": {" "}, "zzz": {"x"}, "contact_name": {"x"},
			}
		}, CapabilityRequestInvalid, []string{"app_type", "bundle_id", "website", "manager_email", "platform[]", "on_store", "screenshot", "agree_1", "agree_2", "contact_name", "zzz"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := newCapabilityRequestServer(t)
			fake.page = strings.Replace(fake.page, `name="on_store" value="no" required`, `name="on_store" value="no" checked`, 1)
			fake.page = strings.Replace(fake.page, `name="on_store" value="yes" required`, `name="on_store" value="yes"`, 1)
			result := fake.submit(t, test.change)
			var fields []string
			for _, issue := range result.Errors {
				fields = append(fields, issue.Field)
			}
			if result.Outcome != test.outcome || !slices.Equal(fields, test.wantFields) || fake.posts != 0 {
				t.Errorf("outcome %q, error fields %q, %d POSTs", result.Outcome, fields, fake.posts)
			}
			if (result.Page != nil) != (test.outcome == CapabilityRequestChanged) {
				t.Errorf("page = %+v", result.Page)
			}
		})
	}
}

func TestSubmitCapabilityRequestSendsFiles(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	fake.post = func(http.ResponseWriter, *http.Request) {}
	image := "\xff\xd8\xff\xe0\r\n\x00image"
	fake.submit(t, func(s *CapabilityRequestSubmission) {
		s.Files = []CapabilityRequestFile{{Field: "screenshot", Name: `My "map".jpg`, Data: []byte(image)}}
	})
	want := capabilityRequestPart{"screenshot", image, `image/jpeg:My "map".jpg`}
	if index := slices.Index(fake.parts, want); index != 11 || fake.posts != 1 || len(fake.parts) != 15 {
		t.Errorf("%d POSTs, parts = %q, want %q in place of the empty file", fake.posts, fake.parts, want)
	}
}

func TestCapabilityRequestFileRules(t *testing.T) {
	tests := []struct {
		attributes string
		accept     []string
		maxBytes   int64
	}{
		{`accept=".docx, .PDF" data-error-message-file-size="File size exceeds the maximum of 5MB." data-error-message-file-extension="This file must be a Word or PDF."`, []string{".docx", ".pdf"}, 5 << 20},
		{`accept="image/*" data-error-message-file-size="At most 1.5 MB."`, []string{"image/*"}, 3 << 19},
		{`data-error-message-file-size="At most 500KB."`, nil, 500 << 10},
		{``, nil, 0},
	}
	for _, test := range tests {
		page := strings.Replace(capabilityRequestFixture(t), `<input type="file" name="screenshot"`, `<input type="file" name="other" `+test.attributes+`><input type="file" name="screenshot"`, 1)
		parsed, err := parseCapabilityRequestPage("example", "https://developer.apple.com/contact/request/example/", []byte(page))
		if err != nil {
			t.Fatal(err)
		}
		index := slices.IndexFunc(parsed.form.Fields, func(field asc.WebCapabilityRequestField) bool { return field.Name == "other" })
		if index < 0 || !slices.Equal(parsed.form.Fields[index].Accept, test.accept) || parsed.form.Fields[index].MaxBytes != test.maxBytes {
			t.Errorf("%s: fields = %+v", test.attributes, parsed.form.Fields)
		}
	}
}

func TestCheckCapabilityRequestFile(t *testing.T) {
	jpeg := "\xff\xd8\xff\xe0"
	documents := []string{".docx", ".pdf", ".tiff", ".png", ".jpg", ".jpeg", ".pages"}
	tests := []struct {
		name, data string
		accept     []string
		maxBytes   int64
		want       string
	}{
		{"a.JPG", jpeg, []string{".jpg"}, 4, ""},
		{"a.jpeg", jpeg, []string{"image/*"}, 0, ""},
		{"a.jpeg", jpeg, []string{"image/jpeg"}, 0, ""},
		{"a.tiff", "II*\x00", documents, 0, ""},
		{"a.pages", "PK", documents, 0, ""},
		{"notes", "x", nil, 0, ""},
		{"a.jpeg", jpeg, []string{".jpg"}, 0, "not an accepted file type (.jpg)"},
		{"jpg", jpeg, []string{".jpg"}, 0, "not an accepted file type"},
		{"a.png", "\x89PNG\r\n\x1a\n", []string{"image/jpeg"}, 0, "not an accepted file type"},
		{"a.jpg", "\x89PNG\r\n\x1a\n", documents, 0, "not image/jpeg"},
		{"a.png", "\x89P", documents, 0, "not image/png"},
		{"a.jpg", "", documents, 0, "is empty"},
		{"a.jpg", jpeg + "x", documents, 4, "larger than 4 bytes"},
		{"a.pdf", strings.Repeat("x", CapabilityRequestMaxFileBytes+1), documents, 1 << 40, "larger than 20971520 bytes"},
	}
	for _, test := range tests {
		field := asc.WebCapabilityRequestField{Accept: test.accept, MaxBytes: test.maxBytes}
		got := checkCapabilityRequestFile(field, CapabilityRequestFile{Name: test.name, Data: []byte(test.data)})
		if (got == "") != (test.want == "") || !strings.Contains(got, test.want) {
			t.Errorf("%s with %v: %q, want %q", test.name, test.accept, got, test.want)
		}
	}
}

func TestSubmitCapabilityRequestVerdicts(t *testing.T) {
	html := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "<html><body><main>"+body+"</main></body></html>")
		}
	}
	redirect := func(status int, target string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", target)
			w.WriteHeader(status)
		}
	}
	thanks := html(http.StatusOK, "<h1>Thank you for your submission.</h1>")
	fixture := capabilityRequestFixture(t)
	page := func(edit ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, strings.NewReplacer(edit...).Replace(fixture))
		}
	}
	marked := page(`name="bundle_id"`, `name="bundle_id" class="warning"`, `Your app is not eligible.</p>`, `</p><p>Read <span class="alert">this first</span>.</p>`)
	tests := []struct {
		name        string
		form        http.HandlerFunc // the page before the POST, if not the fixture
		post, other http.HandlerFunc
		outcome     string
		message     string
		errors      []asc.WebCapabilityRequestIssue
	}{
		{name: "confirmation after a redirect", post: redirect(http.StatusSeeOther, "/contact/request/thanks/"), other: thanks, outcome: CapabilityRequestSent, message: "Thank you for your submission."},
		{
			name: "form again with errors", outcome: CapabilityRequestRejected, message: "with errors",
			post:   page(`<h4>App Information</h4>`, `<p class="error">Check your answers.</p>`, `value="" required="">`, `value="" required=""><span class="error">Unknown Bundle ID.</span>`),
			errors: []asc.WebCapabilityRequestIssue{{Message: "Check your answers."}, {Field: "bundle_id", Message: "Unknown Bundle ID."}},
		},
		{name: "link around a block", post: html(http.StatusOK, `<p>Thank you for your submission.</p>See <a href="/help"><div>Help</div></a>`), outcome: CapabilityRequestSent, message: "Help ("},
		{name: "negated success", post: html(http.StatusOK, "<p>Your request was not successfully submitted.</p>"), outcome: CapabilityRequestUnknown, message: "not successfully"},
		{name: "bare success", post: html(http.StatusOK, "<p>You have successfully signed in.</p>"), outcome: CapabilityRequestUnknown, message: "signed in"},
		{name: "failure after thanks", post: html(http.StatusOK, "<h1>Thank you for your submission.</h1><p>Request ID 1.</p><p>Your request could not be processed.</p>"), outcome: CapabilityRequestUnknown, message: "could not"},
		{name: "confirmation on a condition", post: html(http.StatusOK, "<p>Once your request has been received, we will write to you.</p>"), outcome: CapabilityRequestUnknown, message: "Once"},
		{name: "form again without errors", post: page(), outcome: CapabilityRequestUnknown, message: "without an error"},
		{name: "unclear page", post: html(http.StatusOK, "<h1>Contact Us</h1>"), outcome: CapabilityRequestUnknown, message: "Contact Us"},
		{name: "error page with thanks", post: html(http.StatusOK, "<h1>Something went wrong</h1><p>Thank you for contacting us.</p>"), outcome: CapabilityRequestUnknown, message: "Something went wrong"},
		{name: "confirmation outside the contact section", post: redirect(http.StatusFound, "/account/"), other: thanks, outcome: CapabilityRequestUnknown, message: "did not say what happened"},
		{name: "sign-in after the redirect", post: redirect(http.StatusSeeOther, "/contact/request/thanks/"), other: redirect(http.StatusFound, "https://idmsa.apple.com/IDMSWebAuth/signin.html"), outcome: CapabilityRequestUnknown, message: "could not be read"},
		{name: "question about a confirmation", post: html(http.StatusOK, "<p>How do I know my request was received?</p>"), outcome: CapabilityRequestUnknown, message: "How do I know"},
		{name: "no request", post: html(http.StatusOK, "<p>No request was submitted.</p>"), outcome: CapabilityRequestUnknown, message: "No request"},
		{name: "marks the form already had", form: marked, post: marked, outcome: CapabilityRequestUnknown, message: "without an error"},
		{name: "server error", post: html(http.StatusBadGateway, "<h1>Thank you for your submission.</h1>"), outcome: CapabilityRequestUnknown, message: "502"},
		{name: "sign-in redirect", post: redirect(http.StatusFound, "https://idmsa.apple.com/IDMSWebAuth/signin.html"), outcome: CapabilityRequestUnknown, message: "idmsa.apple.com"},
		{name: "redirect that repeats the POST", post: redirect(http.StatusTemporaryRedirect, "/contact/request/other/"), other: thanks, outcome: CapabilityRequestUnknown, message: "307"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := newCapabilityRequestServer(t)
			fake.post, fake.other = test.post, test.other
			if test.form != nil {
				recorder := httptest.NewRecorder()
				test.form(recorder, nil)
				fake.page = recorder.Body.String()
			}
			result := fake.submit(t, nil)
			if result.Outcome != test.outcome || !strings.Contains(result.Message, test.message) || !reflect.DeepEqual(result.Errors, test.errors) {
				t.Errorf("result = %+v", result)
			}
			if fake.posts != 1 {
				t.Errorf("%d POSTs, want 1", fake.posts)
			}
		})
	}
}

func TestSubmitCapabilityRequestTimeoutIsUnknownAndNotRepeated(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	version := fake.view(t).Version
	next, posts := fake.client.httpClient.Transport, 0
	fake.client.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			posts++
			return nil, context.DeadlineExceeded
		}
		return next.RoundTrip(r)
	})
	result, err := fake.client.SubmitCapabilityRequest(context.Background(), CapabilityRequestSubmission{Form: "example", Version: version, Answers: capabilityRequestAnswers()})
	if err != nil || result.Outcome != CapabilityRequestUnknown || !strings.Contains(result.Message, "in time") || posts != 1 {
		t.Errorf("result = %+v, error = %v, %d POSTs", result, err, posts)
	}
}

func TestSubmitCapabilityRequestReadOnlyModeRefusesThePost(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	version := fake.view(t).Version
	t.Setenv(readonly.EnvVar, "1")
	_, err := fake.client.SubmitCapabilityRequest(context.Background(), CapabilityRequestSubmission{Form: "example", Version: version, Answers: capabilityRequestAnswers()})
	if !errors.Is(err, readonly.ErrRefused) || fake.posts != 0 {
		t.Errorf("error = %v, %d POSTs", err, fake.posts)
	}
}

func TestSubmitCapabilityRequestSelectsTheTeam(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	fake.page = strings.Replace(fake.page, `<input type="hidden" class="hidden" name="contact_team_id" value="TEAM123456">`,
		`<select name="contact_team_id" id="contact_team_id"><option value="">Select</option><option value="TEAM123456">One - TEAM123456</option><option value="TEAM654321">Two - TEAM654321</option></select>`, 1)
	version := fake.view(t).Version
	submission := CapabilityRequestSubmission{Form: "example", Version: version, Answers: capabilityRequestAnswers()}
	if _, err := fake.client.SubmitCapabilityRequest(context.Background(), submission); err == nil || !strings.Contains(err.Error(), "--developer-team") || fake.posts != 0 {
		t.Fatalf("without a team: error = %v, %d POSTs", err, fake.posts)
	}
	fake.post = func(http.ResponseWriter, *http.Request) {}
	fake.client.SetDeveloperTeamSelector("Two")
	fake.submit(t, nil)
	if !slices.Contains(fake.parts, capabilityRequestPart{"contact_team_id", "TEAM654321", ""}) {
		t.Errorf("parts = %q, want the selected team", fake.parts)
	}
}

func TestCapabilityRequestFormThatCannotBeSent(t *testing.T) {
	const submit = `<input type="submit" class="button" id="submit" value="Agree">`
	for name, test := range map[string]struct{ old, new, want string }{
		"no button":             {submit, "", "no button"},
		"disabled button":       {submit, `<input type="submit" value="Agree" disabled>`, "no button"},
		"editable account":      {`value="Jane Doe" readonly`, `value="Jane Doe"`, "contact_name"},
		"another address":       {`action="" method="post"`, `action="/contact/other/" method="post"`, "another way"},
		"another method":        {`action="" method="post"`, `action="" method="get"`, "another way"},
		"another encoding":      {`enctype="multipart/form-data"`, ``, "another way"},
		"address of the button": {submit, `<input type="submit" value="Agree" formaction="/contact/other/">`, "another way"},
		"named buttons":         {submit, `<input type="submit" name="go" value="Agree"><input type="submit" name="go" value="Decline">`, "several buttons"},
		"input in navigation":   {submit, `<nav><input type="checkbox" name="extra" checked></nav>` + submit, `"extra"`},
		"input in a button":     {submit, `<div class="button"><input type="text" name="extra" value="1"></div>` + submit, `"extra"`},
		"unknown read-only":     {submit, `<label>Plan<input name="extra" value="1" readonly></label>` + submit, `"extra"`},
		"repeated question":     {submit, `<label>Again<input name="bundle_id"></label>` + submit, "more than once"},
		"options in questions":  {submit, `<label>One<input type="radio" name="extra" value="1"></label><label>Two<input type="radio" name="extra" value="2"></label>` + submit, "several questions"},
		"input outside":         {`<main id="main"`, `<input name="extra" form="contactForm"><main id="main"`, "outside"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newCapabilityRequestServer(t)
			fake.page = strings.Replace(fake.page, test.old, test.new, 1)
			if fields := fake.view(t).Fields; slices.ContainsFunc(fields, func(field asc.WebCapabilityRequestField) bool { return field.Name == "contact_name" }) {
				t.Errorf("fields = %+v, want no account details", fields)
			}
			if result := fake.submit(t, nil); result.Outcome != CapabilityRequestInvalid || !strings.Contains(result.Message, test.want) || fake.posts != 0 {
				t.Errorf("result = %+v, %d POSTs", result, fake.posts)
			}
		})
	}
	page, err := parseCapabilityRequestPage("default-browser-entitlement", "https://developer.apple.com/contact/request/default-browser-entitlement/", []byte(capabilityRequestFixture(t)))
	if err != nil || !strings.Contains(page.form.Unsupported, "hidden answer") {
		t.Errorf("form with a script: %+v, error = %v", page, err)
	}
}

func TestSubmitCapabilityRequestShowsAndSendsDefaults(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	fake.page = strings.NewReplacer(
		`id="website" maxlength="100"`, `id="website" maxlength="100" value="https://example.com"`,
		`name="manager_email"`, `name="manager_email" value="team@example.com"`,
		`value="iOS"`, `value="iOS" checked`,
		`<option value="audio">`, `<option value="video" disabled>Video</option><option value="audio" selected>`,
		`<input type="submit"`, `<template><input name="unused" value="1"></template><label>Regions<select name="regions" multiple><option selected>EU</option><option selected>US</option></select></label><label>Plan<select name="plan"><option value="x" disabled selected>Select</option><option>Basic</option></select></label><input type="submit"`,
	).Replace(fake.page)
	defaults := map[string][]string{}
	for _, field := range fake.view(t).Fields {
		if slices.ContainsFunc(field.Options, func(option asc.WebCapabilityRequestOption) bool {
			return option.Value == "video" || option.Value == "x"
		}) {
			t.Errorf("%s offers a disabled option: %+v", field.Name, field.Options)
		}
		if field.Default != nil {
			defaults[field.Name] = field.Default
		}
	}
	want := map[string][]string{"app_type": {"audio"}, "website": {"https://example.com"}, "manager_email": {"team@example.com"}, "platform[]": {"iOS"}, "regions": {"EU", "US"}}
	if !reflect.DeepEqual(defaults, want) {
		t.Errorf("defaults = %v, want %v", defaults, want)
	}
	fake.post = func(http.ResponseWriter, *http.Request) {}
	fake.submit(t, func(s *CapabilityRequestSubmission) {
		delete(s.Answers, "platform[]")
		delete(s.Answers, "app_type")
		s.Answers["manager_email"] = []string{""}
	})
	sent := map[string][]string{}
	for _, part := range fake.parts {
		sent[part.name] = append(sent[part.name], part.value)
	}
	want["manager_email"] = []string{""}
	for name, values := range want {
		if !slices.Equal(sent[name], values) {
			t.Errorf("sent %s = %q, want %q", name, sent[name], values)
		}
	}
	for _, name := range []string{"unused", "plan"} {
		if _, ok := sent[name]; ok {
			t.Errorf("sent %s, which a browser does not", name)
		}
	}
}

func TestSubmitCapabilityRequestThatDidNotReachAppleIsAnError(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	submission := CapabilityRequestSubmission{Form: "example", Version: fake.view(t).Version, Answers: capabilityRequestAnswers()}
	next, status := fake.client.httpClient.Transport, http.StatusForbidden
	fake.client.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return nil, &BrokerError{Status: status}
		}
		return next.RoundTrip(r)
	})
	result, err := fake.client.SubmitCapabilityRequest(context.Background(), submission)
	if _, refused := errors.AsType[*BrokerError](err); !refused || result != nil {
		t.Errorf("refused by the broker: result = %+v, error = %v", result, err)
	}
	status = http.StatusGatewayTimeout
	if result, err := fake.client.SubmitCapabilityRequest(context.Background(), submission); err != nil || result.Outcome != CapabilityRequestUnknown {
		t.Errorf("broker timeout: result = %+v, error = %v", result, err)
	}

	fake.client.httpClient.Transport = next
	page, err := fake.client.capabilityRequestPage(context.Background(), "example")
	if err != nil {
		t.Fatal(err)
	}
	fake.server.Close()
	var answer asc.WebCapabilityRequestResult
	if err := fake.client.postCapabilityRequest(context.Background(), page, nil, "multipart/form-data", &answer); !errors.Is(err, ErrRequestNotSent) {
		t.Errorf("no connection: result = %+v, error = %v", answer, err)
	}
}

func TestCapabilityRequestFormAccessErrors(t *testing.T) {
	fake := newCapabilityRequestServer(t)
	fake.other = func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/contact/request/organization/":
			http.Redirect(w, r, "/unauthorized/org-account-holder/", http.StatusFound)
		case "/unauthorized/org-account-holder/":
			_, _ = io.WriteString(w, "<h1>Unauthorized</h1>")
		case "/contact/request/signed-out/":
			http.Redirect(w, r, "https://idmsa.apple.com/IDMSWebAuth/signin.html", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}
	for form, want := range map[string]string{"organization": "Account Holder of an organization", "missing": "no request form named"} {
		_, err := fake.client.ViewCapabilityRequestForm(context.Background(), form)
		unavailable, ok := errors.AsType[*CapabilityRequestUnavailableError](err)
		if !ok || !strings.Contains(err.Error(), want) || unavailable.NotFound != (form == "missing") {
			t.Errorf("%s: error = %v", form, err)
		}
	}
	if _, err := fake.client.ViewCapabilityRequestForm(context.Background(), "signed-out"); !IsDeveloperPortalSessionError(err) {
		t.Errorf("signed out: error = %v", err)
	}
}
