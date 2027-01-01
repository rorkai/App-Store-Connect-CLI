package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebCapabilityRequestsSubmitPrintsTheVerdict(t *testing.T) {
	t.Setenv("ASC_WEB_MIN_REQUEST_INTERVAL", "1ms")
	page, err := os.ReadFile(filepath.Join("..", "..", "web", "testdata", "capability_request_form.html"))
	if err != nil {
		t.Fatal(err)
	}
	originalPersist := persistWebSessionFn
	t.Cleanup(func() { persistWebSessionFn = originalPersist })
	posts, sent, answer := 0, "", ""
	timeout := func(limit time.Duration) func(context.Context) (context.Context, context.CancelFunc) {
		return func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, limit)
		}
	}
	stubWebSessionTransport(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://developer.apple.com/contact/request/example/" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		body := string(page)
		if r.Method == http.MethodPost {
			posts++
			payload, _ := io.ReadAll(r.Body)
			sent = string(payload)
			if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) < 2*time.Hour {
				t.Errorf("the POST with a file has until %v, want the upload timeout", deadline)
			}
			body = "<main><h1>" + answer + "</h1></main>"
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	persistWebSessionFn = func(*webcore.AuthSession) error { return nil }

	d, stdout, stderr := newWebTestDeps()
	d.Timeout, d.UploadTimeout = timeout(time.Hour), timeout(3*time.Hour)
	view := newWebCapabilityRequestsViewCommand(d)
	var form asc.WebCapabilityRequestForm
	if err := view.ParseAndRun(context.Background(), []string{"--form", "example", "--output", "json"}); err != nil {
		t.Fatalf("view error = %v", err)
	}
	if err := json.Unmarshal(stdout.Bytes(), &form); err != nil || form.Form != "example" || form.Version == "" || strings.Contains(stdout.String(), "Jane Doe") {
		t.Fatalf("view output = %s, error = %v", stdout, err)
	}

	dir := t.TempDir()
	answers, image, text := filepath.Join(dir, "answers.json"), filepath.Join(dir, "map.jpg"), filepath.Join(dir, "text.jpg")
	for path, content := range map[string]string{image: "\xff\xd8\xffimage", text: "text"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	complete := `{"app_type":"audio","bundle_id":"com.example.app","platform[]":["iOS","macOS"],"website":null,"app_type_other":null,"on_store":"yes","agree_1":"I Confirm","agree_2":"I Confirm"}`
	for _, test := range []struct {
		answers, file, mode, version, answer, outcome string
		posts                                         int
	}{
		{`{}`, image, "--confirm", form.Version, "", "invalid", 0},
		{complete, text, "--confirm", form.Version, "", "invalid", 0},
		{complete, image, "--confirm", "old", "", "changed", 0},
		{complete, image, "--dry-run", form.Version, "", "ready", 0},
		{complete, image, "--confirm", form.Version, "Contact Us", "unknown", 1},
		{complete, image, "--confirm", form.Version, "Thank you for your submission.", "sent", 2},
	} {
		answer = test.answer
		if err := os.WriteFile(answers, []byte(test.answers), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		submit := newWebCapabilityRequestsSubmitCommand(d)
		err := submit.ParseAndRun(context.Background(), []string{"--form", "example", "--version", test.version, "--answers", answers, "--file", "screenshot=" + test.file, test.mode, "--output", "json"})
		var result asc.WebCapabilityRequestResult
		if jsonErr := json.Unmarshal(stdout.Bytes(), &result); (err == nil) != (test.outcome == "sent" || test.outcome == "ready") || jsonErr != nil || result.Outcome != test.outcome || posts != test.posts {
			t.Errorf("%s: output = %s, error = %v, stderr = %s, %d POSTs", test.outcome, stdout, err, stderr, posts)
		}
		if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err); unknown != (test.outcome == "unknown") {
			t.Errorf("%s: error = %v, unknown = %t", test.outcome, err, unknown)
		}
	}
	if !strings.Contains(sent, `name="screenshot"; filename="map.jpg"`) || !strings.Contains(sent, "\xff\xd8\xffimage\r\n") {
		t.Errorf("sent = %q, want the file", sent)
	}
}

func TestWebCapabilityRequestsSubmitStopsBeforeTheSession(t *testing.T) {
	answers := filepath.Join(t.TempDir(), "answers.json")
	if err := os.WriteFile(answers, []byte(`{"app_type":{"value":"audio"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stubWebSessionTransport(t, func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		return nil, errors.New("no request expected")
	})
	run := func(files ...string) error {
		d, _, _ := newWebTestDeps()
		args := []string{"--form", "example", "--version", "v", "--answers", answers, "--confirm"}
		for _, file := range files {
			args = append(args, "--file", file)
		}
		return newWebCapabilityRequestsSubmitCommand(d).ParseAndRun(context.Background(), args)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), `--answers: the answer to "app_type" must be a string or a list of strings`) {
		t.Errorf("malformed answers: error = %v", err)
	}
	if err := os.WriteFile(answers, []byte(`{"platform[]":[null]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), `--answers: the answer to "platform[]"`) {
		t.Errorf("null in a list: error = %v", err)
	}
	if err := os.WriteFile(answers, []byte(`{"app_type":"audio","app_type":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), `--answers: "app_type" is answered twice`) {
		t.Errorf("repeated question: error = %v", err)
	}
	if err := os.WriteFile(answers, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(answers)
	if err := os.Symlink(answers, filepath.Join(dir, "link.jpg")); err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{
		filepath.Join(dir, "missing.jpg"): "file_not_found", dir: "file_invalid_format", filepath.Join(dir, "link.jpg"): "file_invalid_format",
	}
	if runtime.GOOS != "windows" { // where the space makes the path invalid
		paths[" "+answers] = "file_not_found" // only the path without the space exists
	}
	for path, want := range paths {
		err := run("screenshot=" + path)
		if diagnostic, _ := shared.DiagnosticFromError(err); string(diagnostic.Code) != want || diagnostic.Parameter != "--file" {
			t.Errorf("%s: error = %v, diagnostic = %+v", path, err, diagnostic)
		}
	}
	t.Setenv(readonly.EnvVar, "1")
	if err := run(); !errors.Is(err, readonly.ErrRefused) {
		t.Errorf("read-only mode: error = %v", err)
	}
}
