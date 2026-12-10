package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// Apple's 409 on POST /v1/appStoreVersions when the platform already has an
// unreleased version, with the detail Apple returned live on 2026-09-15.
const versionsCreateBlocked409 = `{"errors":[{"id":"7c2d9e1f-4b3a-4c6d-8e5f-1a2b3c4d5e6f","status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"You cannot create a new version of the App in the current state.","source":{"pointer":"/data/relationships/app"}}]}`

func TestRunVersionsCreateConflictNamesUnreleasedVersion(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_APP_ID", "")

	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests = append(requests, req.Method+" "+req.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appStoreVersions":
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, versionsCreateBlocked409)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appStoreVersions":
			if got := req.URL.Query().Get("filter[platform]"); got != "IOS" {
				t.Fatalf("filter[platform] = %q, want IOS", got)
			}
			if req.URL.Query().Has("filter[versionString]") {
				t.Fatalf("diagnostic query = %q, want every IOS version", req.URL.RawQuery)
			}
			fmt.Fprint(w, `{"data":[`+
				`{"type":"appStoreVersions","id":"ver-live","attributes":{"versionString":"1.0.0","platform":"IOS","appStoreState":"READY_FOR_SALE","createdDate":"2026-01-01T00:00:00Z"}},`+
				`{"type":"appStoreVersions","id":"ver-review","attributes":{"versionString":"1.1.0","platform":"IOS","appVersionState":"WAITING_FOR_REVIEW","createdDate":"2026-08-01T00:00:00Z"}}`+
				`]}`)
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
		}
	}))
	defer server.Close()

	client := newHTTPStatusTestClient(t, server.URL)
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
		return client, nil
	}))

	stdout, stderr := captureCommandOutput(t, func() {
		if code := Run([]string{
			"versions", "create",
			"--app", "app-1",
			"--version", "2.0.0",
			"--output", "json",
		}, "4.0.0"); code != ExitConflict {
			t.Fatalf("Run() exit code = %d, want %d", code, ExitConflict)
		}
	})

	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %v, want the POST then one diagnostic listing", requests)
	}
	for _, want := range []string{
		"Error: versions create: ",
		"You cannot create a new version of the App in the current state.",
		"IOS versions that are not live yet (an unreleased version usually blocks creating another):\n  1.1.0  IOS  WAITING_FOR_REVIEW  ver-review\n",
		`Version 1.1.0 is WAITING_FOR_REVIEW; wait until review finishes or it is released, or inspect it: asc versions view --version-id "ver-review"`,
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "ver-live") {
		t.Fatalf("stderr = %q, want the live version left out of the unreleased list", stderr)
	}
}

func TestRunVersionsCreateConflictJSONErrorsIncludeSpecificHints(t *testing.T) {
	cases := []struct {
		name         string
		versionsJSON string
		versionsCode int
		wantHintSub  []string
	}{
		{
			name:         "editable unreleased version suggests versions update",
			versionsCode: http.StatusOK,
			versionsJSON: `{"data":[{"type":"appStoreVersions","id":"ver-edit","attributes":{"versionString":"1.0.0","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`,
			wantHintSub:  []string{"asc versions update --version-id VERSION_ID --version VERSION", "asc versions list --app APP_ID"},
		},
		{
			name:         "in-review version names list and waiting",
			versionsCode: http.StatusOK,
			versionsJSON: `{"data":[{"type":"appStoreVersions","id":"ver-review","attributes":{"versionString":"1.1.0","platform":"IOS","appVersionState":"WAITING_FOR_REVIEW"}}]}`,
			wantHintSub:  []string{"asc versions list --app APP_ID"},
		},
		{
			name:         "duplicate version names if-exists",
			versionsCode: http.StatusOK,
			versionsJSON: `{"data":[{"type":"appStoreVersions","id":"ver-dup","attributes":{"versionString":"2.0.0","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`,
			wantHintSub:  []string{"--if-exists skip", "--if-exists update", "asc versions list --app APP_ID"},
		},
		{
			name:         "diagnostic read failure keeps fallback hint",
			versionsCode: http.StatusInternalServerError,
			versionsJSON: `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"transient failure"}]}`,
			wantHintSub:  []string{"asc versions list --app APP_ID", "--if-exists"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("DO_NOT_TRACK", "1")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appStoreVersions":
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, versionsCreateBlocked409)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appStoreVersions":
					w.WriteHeader(tc.versionsCode)
					fmt.Fprint(w, tc.versionsJSON)
				default:
					t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
				}
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
				return client, nil
			}))

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run([]string{
					"--error-format", "json",
					"versions", "create",
					"--app", "app-1",
					"--version", "2.0.0",
				}, "4.0.0"); code != ExitConflict {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitConflict)
				}
			})
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("invalid JSON error: %v (%q)", err, stderr)
			}
			if envelope.Error.Hint == "Read the current state and review the change before repeating it." {
				t.Fatalf("got generic fallback hint %q", envelope.Error.Hint)
			}
			for _, want := range tc.wantHintSub {
				if !strings.Contains(envelope.Error.Hint, want) {
					t.Fatalf("hint = %q, missing %q", envelope.Error.Hint, want)
				}
			}
		})
	}
}

func TestRunVersionsCreateBuildConflictDiagnostics(t *testing.T) {
	const versionsCreateBuild409 = `{"errors":[{"id":"b1","status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"The specified pre-release build could not be added.","source":{"pointer":"/data/relationships/build"}}]}`

	cases := []struct {
		name            string
		buildStatus     int
		buildBody       string
		buildVersionRes string
		wantText        []string
		wantJSONHint    string
	}{
		{
			name:         "missing build ID",
			buildStatus:  http.StatusNotFound,
			buildBody:    `{"errors":[{"status":"404","code":"NOT_FOUND","detail":"missing"}]}`,
			wantText:     []string{"Hint:", "No build has this --build-id", "asc builds list --app APP_ID"},
			wantJSONHint: "No build has this --build-id",
		},
		{
			name:         "processing build",
			buildStatus:  http.StatusOK,
			buildBody:    `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"PROCESSING"}}}`,
			wantText:     []string{"Hint:", `processingState is "PROCESSING"`, "asc builds wait --build-id \"build-1\"", "asc versions attach-build"},
			wantJSONHint: "processingState",
		},
		{
			name:            "build already attached to another version",
			buildStatus:     http.StatusOK,
			buildBody:       `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`,
			buildVersionRes: `{"data":{"type":"appStoreVersions","id":"ver-old","attributes":{"versionString":"1.0.0","appVersionState":"READY_FOR_SALE"}}}`,
			wantText:        []string{"Hint:", "Build build-1 is already the build of version 1.0.0", "ver-old"},
			wantJSONHint:    "already attached to another version",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("DO_NOT_TRACK", "1")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appStoreVersions":
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, versionsCreateBuild409)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1":
					w.WriteHeader(tc.buildStatus)
					fmt.Fprint(w, tc.buildBody)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/appStoreVersion":
					if tc.buildVersionRes == "" {
						w.WriteHeader(http.StatusNotFound)
						fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
						return
					}
					w.WriteHeader(http.StatusOK)
					fmt.Fprint(w, tc.buildVersionRes)
				default:
					t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
				}
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
				return client, nil
			}))

			_, textStderr := captureCommandOutput(t, func() {
				if code := Run([]string{"versions", "create", "--app", "app-1", "--version", "2.0.0", "--build-id", "build-1"}, "4.0.0"); code != ExitConflict {
					t.Fatalf("Run() exit code = %d, want %d", code, ExitConflict)
				}
			})
			if strings.Contains(textStderr, "No unreleased IOS version was found") {
				t.Fatalf("text stderr misleadingly blamed missing unreleased versions: %q", textStderr)
			}
			for _, want := range tc.wantText {
				if !strings.Contains(textStderr, want) {
					t.Fatalf("text stderr = %q, missing %q", textStderr, want)
				}
			}

			_, jsonStderr := captureCommandOutput(t, func() {
				if code := Run([]string{"--error-format", "json", "versions", "create", "--app", "app-1", "--version", "2.0.0", "--build-id", "build-1"}, "4.0.0"); code != ExitConflict {
					t.Fatalf("Run(json) exit code = %d, want %d", code, ExitConflict)
				}
			})
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(jsonStderr), &envelope); err != nil {
				t.Fatalf("invalid JSON error: %v (%q)", err, jsonStderr)
			}
			if !strings.Contains(envelope.Error.Hint, tc.wantJSONHint) {
				t.Fatalf("json hint = %q, missing %q", envelope.Error.Hint, tc.wantJSONHint)
			}
		})
	}
}
