package cmdtest

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func useSubscriptionGroupVersionTestServer(t *testing.T, handler http.HandlerFunc) func() (*asc.Client, error) {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return stubServerClient(t, server)
}

func TestSubscriptionGroupVersionsValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"create requires group", []string{"subscriptions", "groups", "versions", "create"}, "--group-id is required"},
		{"list requires group", []string{"subscriptions", "groups", "versions", "list"}, "--group-id is required"},
		{"list validates state", []string{"subscriptions", "groups", "versions", "list", "--group-id", "group-1", "--state", "NOPE"}, "--state must be one of"},
		{"list validates include", []string{"subscriptions", "groups", "versions", "list", "--group-id", "group-1", "--include", "subscriptions"}, "--include must be one of"},
		{"list rejects query flags with next", []string{"subscriptions", "groups", "versions", "list", "--next", "https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/versions?cursor=next", "--state", "READY_FOR_REVIEW"}, "subscriptions groups versions list: --next cannot be combined with --state"},
		{"view requires version", []string{"subscriptions", "groups", "versions", "view"}, "--version-id is required"},
		{"localizations list requires version", []string{"subscriptions", "groups", "versions", "localizations", "list"}, "--version-id is required"},
		{"localizations list rejects query flags with next", []string{"subscriptions", "groups", "versions", "localizations", "list", "--next", "https://api.appstoreconnect.apple.com/v1/subscriptionGroupVersions/version-1/localizations?cursor=next", "--include", "version"}, "subscriptions groups versions localizations list: --next cannot be combined with --include"},
		{"localization create requires version", []string{"subscriptions", "groups", "versions", "localizations", "create", "--name", "Premium", "--locale", "en-US"}, "--version-id is required"},
		{"localization view requires id", []string{"subscriptions", "groups", "versions", "localizations", "view"}, "--id is required"},
		{"localization update requires a change", []string{"subscriptions", "groups", "versions", "localizations", "update", "--id", "loc-1"}, "at least one update flag is required"},
		{"localization update rejects set and clear", []string{"subscriptions", "groups", "versions", "localizations", "update", "--id", "loc-1", "--name", "Premium", "--clear-name"}, "--name cannot be used with --clear-name"},
		{"localization delete requires confirm", []string{"subscriptions", "groups", "versions", "localizations", "delete", "--id", "loc-1"}, "--confirm is required"},
		{"links versions requires group", []string{"subscriptions", "groups", "versions", "links", "versions"}, "--group-id is required"},
		{"links localizations requires version", []string{"subscriptions", "groups", "versions", "links", "localizations"}, "--version-id is required"},
		{"links reject limit with next", []string{"subscriptions", "groups", "versions", "links", "versions", "--next", "https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/relationships/versions?cursor=next", "--limit", "5"}, "--next cannot be combined with --limit"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clientFactoryCalled := false
			client := func() (*asc.Client, error) {
				clientFactoryCalled = true
				return nil, errors.New("client factory must not run during validation")
			}

			stdout, stderr, err := runRootWithDeps(t, client, test.args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", err)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected stderr to contain %q, got %q", test.wantErr, stderr)
			}
			if clientFactoryCalled {
				t.Fatal("expected validation to fail before creating an authenticated client")
			}
		})
	}
}

func TestSubscriptionGroupsListRejectsVersionQueryFlagsWithNext(t *testing.T) {
	_, stderr, err := runRootWithDeps(t, nil, "subscriptions", "groups", "list", "--next", "https://api.appstoreconnect.apple.com/v1/apps/app-1/subscriptionGroups?cursor=next", "--include", "versions")
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}
	if !strings.Contains(stderr, "subscriptions groups list: --next cannot be combined with --include") {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
}

func TestSubscriptionGroupVersionLinksExposeOnlyApplicableOwnerFlag(t *testing.T) {
	tests := []struct {
		name           string
		requiredFlag   string
		irrelevantFlag string
	}{
		{
			name:           "versions",
			requiredFlag:   "group-id",
			irrelevantFlag: "version-id",
		},
		{
			name:           "localizations",
			requiredFlag:   "version-id",
			irrelevantFlag: "group-id",
		},
	}

	links := findCommand(RootCommand("1.2.3"), "subscriptions", "groups", "versions", "links")
	if links == nil {
		t.Fatal("missing subscriptions groups versions links command")
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var commandFound bool
			for _, command := range links.Subcommands {
				if command.Name != test.name {
					continue
				}
				commandFound = true
				if command.FlagSet.Lookup(test.requiredFlag) == nil {
					t.Fatalf("missing required owner flag --%s", test.requiredFlag)
				}
				if command.FlagSet.Lookup(test.irrelevantFlag) != nil {
					t.Fatalf("irrelevant owner flag --%s is exposed", test.irrelevantFlag)
				}
			}
			if !commandFound {
				t.Fatalf("missing links subcommand %q", test.name)
			}
		})
	}
}

func TestSubscriptionGroupVersionsCreateUsesRequiredRelationship(t *testing.T) {
	client := useSubscriptionGroupVersionTestServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.URL.Path != "/v1/subscriptionGroupVersions" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `"subscriptionGroup":{"data":{"type":"subscriptionGroups","id":"group-1"}}`) {
			t.Fatalf("missing group relationship: %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"data":{"type":"subscriptionGroupVersions","id":"version-1","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}}`)
	})

	stdout, stderr, err := runRootWithDeps(t, client, "subscriptions", "groups", "versions", "create", "--group-id", "group-1", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr: %s", stderr)
	}
	var response map[string]any
	if err := json.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatalf("invalid JSON output %q: %v", stdout, err)
	}
	data, _ := response["data"].(map[string]any)
	if data["id"] != "version-1" {
		t.Fatalf("unexpected output: %s", stdout)
	}
}

func TestSubscriptionGroupVersionLocalizationUpdateSendsExplicitNull(t *testing.T) {
	client := useSubscriptionGroupVersionTestServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPatch || req.URL.Path != "/v2/subscriptionGroupLocalizations/loc-1" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `"customAppName":null`) {
			t.Fatalf("missing explicit null: %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"type":"subscriptionGroupLocalizations","id":"loc-1","attributes":{"name":"Premium","locale":"en-US"}}}`)
	})

	_, stderr, err := runRootWithDeps(t, client, "subscriptions", "groups", "versions", "localizations", "update", "--id", "loc-1", "--clear-custom-app-name", "--output", "json")
	if err != nil {
		t.Fatal(err)
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr: %s", stderr)
	}
}

func TestSubscriptionGroupVersionLocalizationsResolveNewestByGroupID(t *testing.T) {
	var hitLocalizationsPath string
	client := useSubscriptionGroupVersionTestServer(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionGroups/group-1/versions":
			_, _ = io.WriteString(w, `{"data":[{"type":"subscriptionGroupVersions","id":"ver-1","attributes":{"version":1}},{"type":"subscriptionGroupVersions","id":"ver-3","attributes":{"version":3}},{"type":"subscriptionGroupVersions","id":"ver-2","attributes":{"version":2}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionGroupVersions/ver-3/localizations":
			hitLocalizationsPath = req.URL.Path
			_, _ = io.WriteString(w, `{"data":[{"type":"subscriptionGroupLocalizations","id":"loc-1","attributes":{"name":"Pro","locale":"en-US"}}]}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
	})

	stdout, stderr, err := runRootWithDeps(t, client, "subscriptions", "groups", "versions", "localizations", "list", "--group-id", "group-1", "--output", "json")
	if err != nil {
		t.Fatalf("unexpected err: %v (stderr: %s)", err, stderr)
	}
	if hitLocalizationsPath != "/v1/subscriptionGroupVersions/ver-3/localizations" {
		t.Fatalf("hit path = %q, want newest version ver-3", hitLocalizationsPath)
	}
	if !strings.Contains(stdout, `"loc-1"`) {
		t.Fatalf("unexpected stdout: %s", stdout)
	}
}

// Catches a versionless group losing the JSON recovery command that the text
// error already names.
func TestSubscriptionGroupVersionLocalizationsWithoutVersionsNameCreateCommand(t *testing.T) {
	client := useSubscriptionGroupVersionTestServer(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/subscriptionGroups/group-1/versions" {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[],"links":{}}`)
	})

	_, _, err := runRootWithDeps(t, client, "subscriptions", "groups", "versions", "localizations", "list", "--group-id", "group-1", "--output", "json")
	if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticResourceNotFound || diagnostic.Parameter != "--group-id" {
		t.Fatalf("err = %v, diagnostic = %+v (ok=%v), want resource_not_found for --group-id", err, diagnostic, ok)
	}
	if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "asc subscriptions groups versions create --group-id GROUP_ID") {
		t.Fatalf("JSON hint = %q, want the group version create command", hint)
	}
}
