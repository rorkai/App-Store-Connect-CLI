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
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/handlertest"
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

// Apple's 409 on POST /v1/appStoreVersions when the version string already
// exists, as recorded live on 2026-09-15 in docs/design/if-exists-idempotent-writes.md.
const versionsCreateDuplicate409 = `{"errors":[{"id":"b068c5c0-b3fa-4d12-aa89-f1b9aa061b28","status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"You cannot create a new version of the App in the current state.","source":{"pointer":"/data/relationships/app"}},{"id":"eb1884a7-e427-42db-ac95-26c49c84a5c2","status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID.DUPLICATE","title":"The provided entity includes an attribute with a value that has already been used","detail":"The version number has been previously used.","source":{"pointer":"/data/attributes/versionString"}}]}`

func TestRunVersionsCreateConflictJSONHintFollowsVersionState(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		wantExitCode int
		createBody   string
		listStatus   int
		listBody     string
		wantJSONHint string
	}{
		{
			name:         "duplicate",
			createBody:   versionsCreateDuplicate409,
			listStatus:   http.StatusOK,
			listBody:     `{"data":[{"type":"appStoreVersions","id":"ver-dup","attributes":{"versionString":"2.0.0","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`,
			wantJSONHint: "This version already exists on the selected platform. Reuse it with --if-exists skip or --if-exists update, or inspect versions with asc versions list --app APP_ID.",
		},
		{
			name:         "editable unreleased",
			createBody:   versionsCreateBlocked409,
			listStatus:   http.StatusOK,
			listBody:     `{"data":[{"type":"appStoreVersions","id":"ver-edit","attributes":{"versionString":"1.1.0","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`,
			wantJSONHint: "An editable unreleased version usually blocks creating another version. Rename it with asc versions update --version-id VERSION_ID --version VERSION, or list versions with asc versions list --app APP_ID.",
		},
		{
			name:         "unreleased in review",
			createBody:   versionsCreateBlocked409,
			listStatus:   http.StatusOK,
			listBody:     `{"data":[{"type":"appStoreVersions","id":"ver-review","attributes":{"versionString":"1.1.0","platform":"IOS","appVersionState":"WAITING_FOR_REVIEW"}}]}`,
			wantJSONHint: "A version that is not live yet and can no longer be edited usually blocks creating another version. Check its state with asc versions list --app APP_ID, then wait until review finishes or it is released, or inspect it with asc versions view --version-id VERSION_ID.",
		},
		{
			name:         "only live versions",
			createBody:   versionsCreateBlocked409,
			listStatus:   http.StatusOK,
			listBody:     `{"data":[{"type":"appStoreVersions","id":"ver-live","attributes":{"versionString":"1.0.0","platform":"IOS","appStoreState":"READY_FOR_SALE"}}]}`,
			wantJSONHint: "Check existing versions with asc versions list --app APP_ID or active review submissions with asc review submissions-list --app APP_ID. An expired or unaccepted agreement may also cause this: asc web business agreements list.",
		},
		{
			name:         "listing read fails",
			createBody:   versionsCreateBlocked409,
			listStatus:   http.StatusInternalServerError,
			listBody:     `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"fixture listing failure"}]}`,
			wantJSONHint: "Check existing versions with `asc versions list --app APP_ID --platform PLATFORM` and reuse an existing version with `--if-exists skip` or `--if-exists update`, or rename an editable version with `asc versions update --version-id VERSION_ID --version VERSION`.",
		},
		{
			name:         "if-exists read-back fails",
			args:         []string{"--if-exists", "skip"},
			wantExitCode: ExitAuth,
			createBody:   versionsCreateDuplicate409,
			listStatus:   http.StatusForbidden,
			listBody:     `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"fixture read-back failure"}]}`,
			wantJSONHint: "Check the active credentials with asc auth status and verify access to the selected resource.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_MAX_RETRIES", "0")
			t.Setenv("DO_NOT_TRACK", "1")

			fixture := handlertest.New(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodPost && req.URL.Path == "/v1/appStoreVersions":
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, tc.createBody)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appStoreVersions":
					w.WriteHeader(tc.listStatus)
					fmt.Fprint(w, tc.listBody)
				default:
					fixture.Respond(w, "unexpected request %s %s", req.Method, req.URL.Path)
				}
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
				return client, nil
			}))

			stdout, stderr := captureCommandOutput(t, func() {
				args := append([]string{
					"--error-format", "json",
					"versions", "create", "--app", "app-1", "--version", "2.0.0",
				}, tc.args...)
				wantExitCode := ExitConflict
				if tc.wantExitCode != 0 {
					wantExitCode = tc.wantExitCode
				}
				if code := Run(args, "4.0.0"); code != wantExitCode {
					t.Errorf("Run() exit code = %d, want %d", code, wantExitCode)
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
			if envelope.Error.Hint != tc.wantJSONHint {
				t.Fatalf("hint = %q, want %q", envelope.Error.Hint, tc.wantJSONHint)
			}
		})
	}
}
