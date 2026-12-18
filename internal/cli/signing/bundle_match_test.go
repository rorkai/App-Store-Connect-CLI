package signing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRemoveWrittenSigningFilesRemovesOnlyUnchangedFiles(t *testing.T) {
	dir := t.TempDir()
	profilePath := filepath.Join(dir, "App.mobileprovision")
	certPath := filepath.Join(dir, "cert.cer")
	if err := os.WriteFile(profilePath, []byte("profile"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, []byte("replaced by someone else"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := removeWrittenSigningFiles(dir, []writtenSigningFile{
		{path: profilePath, data: []byte("profile")},
		{path: certPath, data: []byte("cert")},
	})
	if err == nil || !strings.Contains(err.Error(), "changed after it was written") {
		t.Fatalf("err = %v, want a changed-file error", err)
	}
	if _, err := os.Stat(profilePath); !os.IsNotExist(err) {
		t.Fatalf("unchanged partial file still present: %v", err)
	}
	if data, err := os.ReadFile(certPath); err != nil || string(data) != "replaced by someone else" {
		t.Fatalf("changed file was touched: %q, %v", data, err)
	}
}

func TestBundleIdentifierMatches(t *testing.T) {
	tests := []struct {
		parent    string
		candidate string
		expand    bool
		want      bool
	}{
		{parent: "com.app", candidate: "com.app", expand: false, want: true},
		{parent: "com.app", candidate: "com.app.widget", expand: false, want: false},
		{parent: "com.app", candidate: "com.app.widget", expand: true, want: true},
		{parent: "com.app", candidate: "com.app.clip", expand: true, want: true},
		{parent: "com.app", candidate: "com.apple.other", expand: true, want: false},
		{parent: "com.app", candidate: "com.app.*", expand: true, want: false},
		{parent: "com.example.*", candidate: "com.example.app", expand: true, want: false},
	}
	for _, test := range tests {
		if got := bundleIdentifierMatches(test.parent, test.candidate, test.expand); got != test.want {
			t.Fatalf("parent %q candidate %q expand %v = %v, want %v", test.parent, test.candidate, test.expand, got, test.want)
		}
	}
}

func TestListSigningBundleIDsReadsEveryFilteredPage(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		requests = append(requests, req.URL.RawQuery)
		if req.URL.Query().Get("cursor") == "2" {
			_, _ = io.WriteString(w, `{"data":[
				{"type":"bundleIds","id":"id-app","attributes":{"identifier":"com.app","platform":"IOS"}},
				{"type":"bundleIds","id":"id-clip","attributes":{"identifier":"com.app.clip","platform":"IOS"}}
			],"links":{}}`)
			return
		}
		if got := req.URL.Query().Get("filter[identifier]"); got != "com.app" {
			t.Errorf("filter[identifier] = %q, want com.app", got)
		}
		if got := req.URL.Query().Get("limit"); got != "200" {
			t.Errorf("limit = %q, want 200", got)
		}
		_, _ = io.WriteString(w, `{"data":[
			{"type":"bundleIds","id":"id-widget","attributes":{"identifier":"com.app.widget","platform":"IOS"}},
			{"type":"bundleIds","id":"id-wild","attributes":{"identifier":"com.app.*","platform":"IOS"}},
			{"type":"bundleIds","id":"id-other","attributes":{"identifier":"com.apple.other","platform":"IOS"}}
		],"links":{"next":"https://api.appstoreconnect.apple.com/v1/bundleIds?cursor=2"}}`)
	}))
	t.Cleanup(server.Close)
	client := newSigningFetchServerTestClient(t, server)

	matched, err := listSigningBundleIDs(context.Background(), client, "com.app", "IOS_APP_STORE", true)
	if err != nil {
		t.Fatalf("listSigningBundleIDs: %v", err)
	}
	got := make([]string, 0, len(matched))
	for _, item := range matched {
		got = append(got, item.Attributes.Identifier)
	}
	if strings.Join(got, ",") != "com.app,com.app.widget,com.app.clip" {
		t.Fatalf("matched = %v, want the exact ID first, then extensions from every page", got)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %v, want 2 pages", requests)
	}
}

func TestListSigningBundleIDsRejectsRepeatedNextURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"type":"bundleIds","id":"id-app","attributes":{"identifier":"com.app"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/bundleIds?cursor=2"}}`)
	}))
	t.Cleanup(server.Close)
	client := newSigningFetchServerTestClient(t, server)

	if _, err := listSigningBundleIDs(context.Background(), client, "com.app", "IOS_APP_STORE", true); err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("err = %v, want a repeated pagination error", err)
	}
}

func TestMatchedSyncTargetBundlesRejectsMoreThanBatchLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		items := []string{`{"type":"bundleIds","id":"id-app","attributes":{"identifier":"com.app"}}`}
		for i := 0; i < maxSigningSyncTargets; i++ {
			items = append(items, fmt.Sprintf(`{"type":"bundleIds","id":"id-%d","attributes":{"identifier":"com.app.ext%d"}}`, i, i))
		}
		_, _ = io.WriteString(w, `{"data":[`+strings.Join(items, ",")+`],"links":{}}`)
	}))
	t.Cleanup(server.Close)
	client := newSigningFetchServerTestClient(t, server)

	_, err := matchedSyncTargetBundles(context.Background(), client, "com.app", "IOS_APP_STORE")
	if err == nil || !strings.Contains(err.Error(), "matched 33 bundle IDs") {
		t.Fatalf("err = %v, want a target limit error", err)
	}
}

func TestSigningFetchSelectsBundleIDForProfilePlatform(t *testing.T) {
	tests := []struct {
		name            string
		profileType     string
		bundles         string
		args            []string
		wantBundle      string
		wantCandidates  string
		wantPlatformErr bool
	}{
		{
			name:        "iOS profile skips a macOS bundle ID listed first",
			profileType: "IOS_APP_STORE",
			bundles:     `{"type":"bundleIds","id":"bundle-mac","attributes":{"identifier":"com.example.app","platform":"MAC_OS"}},{"type":"bundleIds","id":"bundle-ios","attributes":{"identifier":"com.example.app","platform":"IOS"}}`,
			wantBundle:  "bundle-ios",
		},
		{
			name:        "macOS profile skips an iOS bundle ID listed first",
			profileType: "MAC_APP_STORE",
			bundles:     `{"type":"bundleIds","id":"bundle-ios","attributes":{"identifier":"com.example.app","platform":"IOS"}},{"type":"bundleIds","id":"bundle-mac","attributes":{"identifier":"com.example.app","platform":"MAC_OS"}}`,
			wantBundle:  "bundle-mac",
		},
		{
			name:           "two bundle IDs fit the profile platform",
			profileType:    "IOS_APP_STORE",
			bundles:        `{"type":"bundleIds","id":"bundle-ios","attributes":{"identifier":"com.example.app","platform":"IOS"}},{"type":"bundleIds","id":"bundle-mac","attributes":{"identifier":"com.example.app","platform":"MAC_OS"}},{"type":"bundleIds","id":"bundle-universal","attributes":{"identifier":"com.example.app","platform":"UNIVERSAL"}}`,
			wantCandidates: "bundle-ios,bundle-universal",
		},
		{
			name:            "iOS profile refuses an identifier registered only for macOS",
			profileType:     "IOS_APP_STORE",
			bundles:         `{"type":"bundleIds","id":"bundle-mac","attributes":{"identifier":"com.example.app","platform":"MAC_OS"}}`,
			wantPlatformErr: true,
		},
		{
			name:        "matched extensions skip one registered only for macOS",
			profileType: "IOS_APP_STORE",
			bundles:     `{"type":"bundleIds","id":"bundle-finder","attributes":{"identifier":"com.example.app.finder","platform":"MAC_OS"}},{"type":"bundleIds","id":"bundle-ios","attributes":{"identifier":"com.example.app","platform":"IOS"}}`,
			args:        []string{"--match-extensions"},
			wantBundle:  "bundle-ios",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var profileBundles []string
			client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds":
					return signingFetchJSONResponse(http.StatusOK, `{"data":[`+test.bundles+`],"links":{}}`)
				case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/bundleIds/") && strings.HasSuffix(req.URL.Path, "/profiles"):
					return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
					return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"certificates","id":"cert-1","attributes":{"certificateType":"DISTRIBUTION","activated":true,"expirationDate":"2100-01-01T00:00:00Z"}}]}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/profiles":
					var payload struct {
						Data struct {
							Relationships struct {
								BundleID struct {
									Data struct {
										ID string `json:"id"`
									} `json:"data"`
								} `json:"bundleId"`
							} `json:"relationships"`
						} `json:"data"`
					}
					body, _ := io.ReadAll(req.Body)
					if err := json.Unmarshal(body, &payload); err != nil {
						t.Fatalf("decode profile create: %v", err)
					}
					profileBundles = append(profileBundles, payload.Data.Relationships.BundleID.Data.ID)
					return signingFetchJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"stop after the create request"}]}`)
				default:
					t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
					return nil
				}
			})
			d, _, _ := newSigningTestDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(append([]string{
				"--bundle-id", "com.example.app",
				"--profile-type", test.profileType,
				"--create-missing",
				"--output", t.TempDir(),
			}, test.args...)); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())

			if test.wantPlatformErr {
				var platformErr *shared.BundleIDPlatformError
				if !errors.As(err, &platformErr) || len(profileBundles) != 0 {
					t.Fatalf("err = %v, profile creates = %v; want a platform error before any create", err, profileBundles)
				}
				return
			}
			if test.wantBundle == "" {
				var ambiguous *shared.AmbiguousSelectionError
				if !errors.As(err, &ambiguous) || len(profileBundles) != 0 {
					t.Fatalf("err = %v, profile creates = %v; want an ambiguity error before any create", err, profileBundles)
				}
				var candidates []string
				for _, candidate := range ambiguous.Candidates {
					candidates = append(candidates, candidate.ID)
				}
				if strings.Join(candidates, ",") != test.wantCandidates {
					t.Fatalf("ambiguity candidates = %v, want %s", candidates, test.wantCandidates)
				}
				return
			}
			if strings.Join(profileBundles, ",") != test.wantBundle {
				t.Fatalf("profile created for bundle IDs %v, want %s", profileBundles, test.wantBundle)
			}
		})
	}
}
