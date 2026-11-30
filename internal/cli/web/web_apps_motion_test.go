package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/handlertest"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// appMotionFixture models one App Store version and the App Motion
// Information App Store Connect stores on it.
type appMotionFixture struct {
	asserter *handlertest.Asserter
	platform string
	// label is the JSON value of hasHighMotionLabel: null, true, false, or
	// anything else Apple might send.
	label     string
	omitLabel bool
	writes    []string
	// dropWrites models a PATCH that Apple acknowledges without storing it.
	dropWrites       bool
	failVerification bool
}

func newAppMotionFixture(t *testing.T) *appMotionFixture {
	t.Helper()
	fixture := &appMotionFixture{asserter: handlertest.New(t), platform: "VISION_OS", label: "null"}
	server := httptest.NewServer(fixture)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse fixture URL: %v", err)
	}
	transport := customAppUsersRewriteTransport{target: target, base: server.Client().Transport}
	session := &webcore.AuthSession{Client: &http.Client{Transport: transport}}

	originalResolve := resolveSessionFn
	originalNewClient := newWebClientFn
	resolveSessionFn = func(_ context.Context, _, _, _ string) (*webcore.AuthSession, string, error) {
		return session, "fixture", nil
	}
	newWebClientFn = webcore.NewClient
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_WEB_MIN_REQUEST_INTERVAL", "0")
	t.Cleanup(func() {
		resolveSessionFn = originalResolve
		newWebClientFn = originalNewClient
	})
	return fixture
}

func (f *appMotionFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	path := strings.TrimPrefix(r.URL.Path, "/iris/v1")
	if path != "/appStoreVersions/version-1" {
		f.asserter.Respond(w, "unexpected request: %s %s", r.Method, r.URL.RequestURI())
		return
	}
	switch r.Method {
	case http.MethodGet:
		if f.failVerification && len(f.writes) != 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"errors":[{"status":"503","detail":"private-motion"}]}`)
			return
		}
		if r.URL.Query().Get("fields[appStoreVersions]") != "platform,hasHighMotionLabel" {
			f.asserter.Respond(w, "unexpected version query: %s", r.URL.RawQuery)
			return
		}
		attributes := `"platform":"` + f.platform + `"`
		if !f.omitLabel {
			attributes += `,"hasHighMotionLabel":` + f.label
		}
		_, _ = io.WriteString(w, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{`+attributes+`}},"links":{"self":"https://appstoreconnect.apple.com/iris/v1/appStoreVersions/version-1"},"unknownTopLevel":{"keep":true}}`)
	case http.MethodPatch:
		f.writes = append(f.writes, r.Method+" "+path)
		if r.Header.Get("X-CSRF-ITC") != "[asc-ui]" {
			f.asserter.Respond(w, "PATCH %s is missing the X-CSRF-ITC header", path)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Data struct {
				Type       string                     `json:"type"`
				ID         string                     `json:"id"`
				Attributes map[string]json.RawMessage `json:"attributes"`
			} `json:"data"`
		}
		var members map[string]map[string]json.RawMessage
		if err := json.Unmarshal(body, &payload); err != nil || json.Unmarshal(body, &members) != nil {
			f.asserter.Respond(w, "decode update body %s: %v", body, err)
			return
		}
		label, ok := payload.Data.Attributes["hasHighMotionLabel"]
		if payload.Data.Type != "appStoreVersions" || payload.Data.ID != "version-1" || len(payload.Data.Attributes) != 1 || !ok || len(members["data"]) != 3 {
			f.asserter.Respond(w, "unexpected update body: %s", body)
			return
		}
		if !f.dropWrites {
			f.label = string(label)
		}
		_, _ = io.WriteString(w, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"`+f.platform+`","hasHighMotionLabel":`+string(label)+`}}}`)
	default:
		f.asserter.Respond(w, "unexpected request: %s %s", r.Method, r.URL.RequestURI())
	}
}

func TestWebAppsMotionSetWritesOnlyWhatChanged(t *testing.T) {
	for _, tc := range []struct {
		name         string
		stored       string
		highMotion   string
		wantWrites   []string
		wantStored   string
		wantPrevious any
		wantStatus   string
	}{
		{name: "answers an unanswered question", stored: "null", highMotion: "true", wantWrites: []string{"PATCH /appStoreVersions/version-1"}, wantStored: "true", wantPrevious: nil, wantStatus: "updated"},
		{name: "changes the stored answer", stored: "true", highMotion: "false", wantWrites: []string{"PATCH /appStoreVersions/version-1"}, wantStored: "false", wantPrevious: true, wantStatus: "updated"},
		{name: "leaves a matching answer unchanged", stored: "false", highMotion: "false", wantStored: "false", wantPrevious: false, wantStatus: "unchanged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAppMotionFixture(t)
			fixture.label = tc.stored
			stdout, err := runSandboxEntitlementsCommand(t, newWebAppsMotionSetCommand,
				"--version-id", "version-1", "--high-motion", tc.highMotion, "--confirm", "--output", "json")
			if err != nil {
				t.Fatalf("set: %v", err)
			}
			if strings.Join(fixture.writes, ",") != strings.Join(tc.wantWrites, ",") {
				t.Fatalf("writes = %v, want %v", fixture.writes, tc.wantWrites)
			}
			if fixture.label != tc.wantStored {
				t.Fatalf("stored hasHighMotionLabel = %s, want %s", fixture.label, tc.wantStored)
			}
			assertSandboxReceiptJSON(t, stdout, map[string]any{
				"versionId":                  "version-1",
				"platform":                   "VISION_OS",
				"hasHighMotionLabel":         tc.highMotion == "true",
				"previousHasHighMotionLabel": tc.wantPrevious,
				"changed":                    tc.wantStatus != "unchanged",
				"status":                     tc.wantStatus,
			})
		})
	}
}

func TestWebAppsMotionSetRefusesBeforeWriting(t *testing.T) {
	for _, tc := range []struct {
		name      string
		platform  string
		label     string
		omitLabel bool
		wantErr   string
	}{
		{name: "a version of another platform", platform: "IOS", label: "null", wantErr: "applies only to VISION_OS versions"},
		{name: "an answer Apple did not send as a boolean", platform: "VISION_OS", label: `"YES"`, wantErr: "hasHighMotionLabel"},
		{name: "a response missing the requested answer", platform: "VISION_OS", omitLabel: true, wantErr: "missing hasHighMotionLabel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAppMotionFixture(t)
			fixture.platform, fixture.label, fixture.omitLabel = tc.platform, tc.label, tc.omitLabel
			stdout, err := runSandboxEntitlementsCommand(t, newWebAppsMotionSetCommand,
				"--version-id", "version-1", "--high-motion", "true", "--confirm", "--output", "json")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want it to mention %q", err, tc.wantErr)
			}
			if stdout != "" || len(fixture.writes) != 0 {
				t.Fatalf("stdout = %q, writes = %v; want no receipt and no write", stdout, fixture.writes)
			}
		})
	}
}

func TestWebAppsMotionSetRecoversAfterAcknowledgedWrite(t *testing.T) {
	for _, name := range []string{"different answer", "verification failed"} {
		t.Run(name, func(t *testing.T) {
			fixture := newAppMotionFixture(t)
			fixture.dropWrites = name == "different answer"
			fixture.failVerification = name == "verification failed"
			stdout, err := runSandboxEntitlementsCommand(t, newWebAppsMotionSetCommand,
				"--version-id", "version-1", "--high-motion", "true", "--confirm", "--output", "json")
			if err == nil || stdout != "" || strings.Join(fixture.writes, ",") != "PATCH /appStoreVersions/version-1" {
				t.Fatalf("error=%v stdout=%q writes=%v, want one PATCH and no receipt", err, stdout, fixture.writes)
			}
			hint := shared.JSONRecoveryHint(err)
			if !strings.Contains(hint, "Apple acknowledged the update") ||
				!strings.Contains(hint, "asc web apps motion view --version-id VERSION_ID") ||
				strings.Contains(hint, "version-1") || strings.Contains(hint, "private-motion") {
				t.Fatalf("missing safe acknowledgement recovery: %q", hint)
			}
		})
	}
}

func TestWebAppsMotionViewPreservesAppleEnvelope(t *testing.T) {
	fixture := newAppMotionFixture(t)

	stdout, err := runSandboxEntitlementsCommand(t, newWebAppsMotionViewCommand, "--version-id", "version-1", "--output", "json")
	if err != nil {
		t.Fatalf("json view: %v", err)
	}
	var envelope struct {
		Data struct {
			Attributes map[string]json.RawMessage `json:"attributes"`
		} `json:"data"`
		UnknownTopLevel map[string]bool `json:"unknownTopLevel"`
	}
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil || string(envelope.Data.Attributes["hasHighMotionLabel"]) != "null" || !envelope.UnknownTopLevel["keep"] {
		t.Fatalf("json output does not preserve Apple's envelope: %q (%v)", stdout, err)
	}

	for label, want := range map[string]string{"null": "Not set", "true": "Yes", "false": "No"} {
		fixture.label = label
		stdout, err = runSandboxEntitlementsCommand(t, newWebAppsMotionViewCommand, "--version-id", "version-1", "--output", "table")
		if err != nil {
			t.Fatalf("table view: %v", err)
		}
		for _, cell := range []string{"version-1", "VISION_OS", want} {
			if !strings.Contains(stdout, cell) {
				t.Fatalf("table output for %s missing %q: %q", label, cell, stdout)
			}
		}
	}
	if len(fixture.writes) != 0 {
		t.Fatalf("view wrote: %v", fixture.writes)
	}
}
