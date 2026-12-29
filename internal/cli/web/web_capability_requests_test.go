package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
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
	posts := 0
	stubWebSessionTransport(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://developer.apple.com/contact/request/example/" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		body := string(page)
		if r.Method == http.MethodPost {
			posts++
			body = "<main><h1>Thank you for your submission.</h1></main>"
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	persistWebSessionFn = func(*webcore.AuthSession) error { return nil }

	d, stdout, stderr := newWebTestDeps()
	view := newWebCapabilityRequestsViewCommand(d)
	var form asc.WebCapabilityRequestForm
	if err := view.ParseAndRun(context.Background(), []string{"--form", "example", "--output", "json"}); err != nil {
		t.Fatalf("view error = %v", err)
	}
	if err := json.Unmarshal(stdout.Bytes(), &form); err != nil || form.Form != "example" || form.Version == "" || strings.Contains(stdout.String(), "Jane Doe") {
		t.Fatalf("view output = %s, error = %v", stdout, err)
	}

	answers := filepath.Join(t.TempDir(), "answers.json")
	complete := `{"app_type":"audio","bundle_id":"com.example.app","platform[]":["iOS","macOS"],"website":null,"on_store":"yes","agree_1":"I Confirm","agree_2":"I Confirm"}`
	for _, test := range []struct {
		answers, mode, outcome string
		posts                  int
	}{
		{`{}`, "--confirm", "invalid", 0},
		{complete, "--dry-run", "ready", 0},
		{complete, "--confirm", "sent", 1},
	} {
		if err := os.WriteFile(answers, []byte(test.answers), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		submit := newWebCapabilityRequestsSubmitCommand(d)
		err := submit.ParseAndRun(context.Background(), []string{"--form", "example", "--version", form.Version, "--answers", answers, test.mode, "--output", "json"})
		var result asc.WebCapabilityRequestResult
		if jsonErr := json.Unmarshal(stdout.Bytes(), &result); err != nil || jsonErr != nil || result.Outcome != test.outcome || posts != test.posts {
			t.Errorf("%s: output = %s, error = %v, stderr = %s, %d POSTs", test.outcome, stdout, err, stderr, posts)
		}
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
	run := func() error {
		d, _, _ := newWebTestDeps()
		return newWebCapabilityRequestsSubmitCommand(d).ParseAndRun(context.Background(), []string{"--form", "example", "--version", "v", "--answers", answers, "--confirm"})
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), `--answers: the answer to "app_type" must be a string or a list of strings`) {
		t.Errorf("malformed answers: error = %v", err)
	}
	t.Setenv(readonly.EnvVar, "1")
	if err := run(); !errors.Is(err, readonly.ErrRefused) {
		t.Errorf("read-only mode: error = %v", err)
	}
}
