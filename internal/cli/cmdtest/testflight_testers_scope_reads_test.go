package cmdtest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestTesterReconciliationReadsStayInScope(t *testing.T) {
	for _, command := range []string{"add", "import"} {
		for _, tc := range []struct {
			name, path, next string
			allowed          bool
		}{
			{name: "tester redirect", path: "/v1/betaTesters"},
			{name: "group discovery redirect", path: "/v1/apps/app-1/betaGroups"},
			{name: "group membership redirect", path: "/v1/betaTesters/t1/relationships/betaGroups"},
			{name: "build ownership redirect", path: "/v1/builds/b1/relationships/app"},
			{name: "build membership redirect", path: "/v1/builds/b1/relationships/individualTesters"},
			{name: "group discovery continuation", path: "/v1/apps/app-1/betaGroups", next: "/fixture/scope-sentinel"},
			{name: "group membership continuation", path: "/v1/betaTesters/t1/relationships/betaGroups", next: "/fixture/scope-sentinel"},
			{name: "build membership continuation", path: "/v1/builds/b1/relationships/individualTesters", next: "/fixture/scope-sentinel"},
			{name: "changed tester filter", path: "/v1/betaTesters", next: "/v1/betaTesters?filter%5Bapps%5D=other"},
			{name: "unscoped tester page without cursor", path: "/v1/betaTesters", next: "/v1/betaTesters?limit=200"},
			{name: "tester cursor adds unrelated expansion", path: "/v1/betaTesters", next: "/v1/betaTesters?cursor=two&include=apps"},
			{name: "tester cursor reorders sparse fields", path: "/v1/betaTesters", next: "/v1/betaTesters?cursor=two&fields%5BbetaTesters%5D=state,inviteType,lastName,firstName,email", allowed: true},
			{name: "opaque tester cursor", path: "/v1/betaTesters", next: "/v1/betaTesters?cursor=two", allowed: true},
		} {
			if command == "import" && strings.HasPrefix(tc.path, "/v1/builds/") {
				continue
			}
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				t.Setenv("ASC_APP_ID", "")
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
				writes, escaped := 0, 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if r.Method != http.MethodGet {
						writes++
						w.WriteHeader(http.StatusNoContent)
						return
					}
					if r.URL.Path == tc.path && r.URL.Query().Get("cursor") == "" && tc.next == "" {
						http.Redirect(w, r, "/fixture/scope-sentinel", http.StatusTemporaryRedirect)
						return
					}
					if tc.name == "unscoped tester page without cursor" && r.URL.Path == "/v1/betaTesters" && r.URL.RawQuery == "limit=200" {
						escaped++
						_, _ = w.Write([]byte(`{"data":[{"type":"betaTesters","id":"foreign","attributes":{"email":"tester@example.com"}}]}`))
						return
					}
					if tc.allowed && r.URL.Path == "/v1/betaTesters" && r.URL.Query().Get("cursor") == "two" {
						q := r.URL.Query()
						fields := q.Get("fields[betaTesters]")
						validFields := fields == "email,firstName,lastName,inviteType,state" || fields == "state,inviteType,lastName,firstName,email"
						if q.Get("filter[apps]") != "app-1" || q.Get("filter[email]") != "tester@example.com" || !validFields {
							t.Errorf("tester page omitted request scope: %v", q)
						}
					}
					var body string
					switch r.URL.Path {
					case "/v1/apps/app-1/betaGroups":
						body = `{"data":[{"type":"betaGroups","id":"g1","attributes":{"name":"Beta"}}]}`
					case "/v1/betaTesters", "/fixture/scope-sentinel":
						if r.URL.Path == "/fixture/scope-sentinel" {
							escaped++
						}
						body = `{"data":[{"type":"betaTesters","id":"t1","attributes":{"email":"tester@example.com"}}]}`
					case "/v1/betaTesters/foreign/relationships/betaGroups":
						body = `{"data":[]}`
					case "/v1/betaTesters/t1/relationships/betaGroups":
						body = `{"data":[{"type":"betaGroups","id":"g1"}]}`
					case "/v1/builds/b1/relationships/app":
						body = `{"data":{"type":"apps","id":"app-1"}}`
					case "/v1/builds/b1/relationships/individualTesters":
						body = `{"data":[{"type":"betaTesters","id":"t1"}]}`
					default:
						t.Errorf("unexpected request %s %s", r.Method, r.URL)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if r.URL.Path == tc.path && r.URL.Query().Get("cursor") == "" && tc.next != "" {
						var document map[string]any
						if err := json.Unmarshal([]byte(body), &document); err != nil {
							t.Error(err)
							return
						}
						if tc.name == "unscoped tester page without cursor" {
							document["data"] = []any{}
						}
						document["links"] = map[string]string{"next": tc.next}
						if err := json.NewEncoder(w).Encode(document); err != nil {
							t.Error(err)
						}
						return
					}
					_, _ = w.Write([]byte(body))
				}))
				defer server.Close()
				args := []string{"testflight", "testers", command, "--app", "app-1"}
				if command == "add" {
					args = append(args, "--email", "tester@example.com", "--group", "Beta", "--build-id", "b1")
				} else {
					path := filepath.Join(t.TempDir(), "testers.csv")
					if err := os.WriteFile(path, []byte("email,groups\ntester@example.com,Beta\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					args = append(args, "--input", path, "--confirm")
				}
				stdout, stderr, err := runRootWithDeps(t, stubServerClient(t, server), args...)
				if (err == nil) != tc.allowed || escaped != 0 || writes != 0 {
					t.Fatalf("scope result: allowed=%t escaped=%d writes=%d stdout=%s stderr=%s err=%v", tc.allowed, escaped, writes, stdout, stderr, err)
				}
			})
		}
	}
}

// Sent as it is, a bundle ID reaches App Store Connect as an app ID. It must
// match a bundle ID exactly, never an app name.
func TestTestersCommandsLookUpApp(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.app", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"1001","attributes":{"bundleId":"com.example.app"}}]}`))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=1001"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-1"}]}`))
	if stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "testers", "list", "--app", "com.example.app", "--output", "json"); err != nil || !strings.Contains(stdout, "tester-1") {
		t.Fatalf("stdout = %q, err = %v", stdout, err)
	}

	csvPath := filepath.Join(t.TempDir(), "testers.csv")
	if err := os.WriteFile(csvPath, []byte("email\na@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "--email", "a@example.com", "--group", "Beta"},
		{"remove", "--email", "a@example.com", "--confirm"},
		{"invite", "--email", "a@example.com"},
		{"export", "--output", filepath.Join(t.TempDir(), "out.csv")},
		{"import", "--input", csvPath, "--dry-run"},
		{"metrics", "--tester-id", "tester-1"},
	} {
		t.Run(args[0], func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.missing", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			_, _, err := runRootWithDeps(t, stubClient(t, reg), append([]string{"testflight", "testers", args[0], "--app", "com.missing"}, args[1:]...)...)
			if err == nil || !strings.Contains(err.Error(), `no app found for bundle ID "com.missing"`) {
				t.Fatalf("error = %v, want the app lookup to fail", err)
			}
		})
	}
}

func TestTestersReadsWithoutAppLookup(t *testing.T) {
	t.Setenv("ASC_APP_ID", "com.missing")
	for _, test := range []struct {
		name  string
		query []string
		args  []string
	}{
		{"list build alone", []string{"filter[builds]=build-1"}, []string{"list", "--build-id", "build-1"}},
		{"export build alone", []string{"filter[builds]=build-1", "limit=200"}, []string{"export", "--build-id", "build-1", "--output", filepath.Join(t.TempDir(), "out.csv")}},
		{"list several apps", []string{"filter[apps]=1001,1002"}, []string{"list", "--app", "1001,1002"}},
		{"export several apps", []string{"filter[apps]=1001,1002", "limit=200"}, []string{"export", "--app", "1001,1002", "--output", filepath.Join(t.TempDir(), "out.csv")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/betaTesters", test.query...), asctest.JSON(http.StatusOK, `{"data":[]}`))
			if _, _, err := runRootWithDeps(t, stubClient(t, reg), append([]string{"testflight", "testers"}, test.args...)...); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Each command sends the ID of the app whose bundle ID is exactly --app, and
// sends nothing more when there is none.
func TestAppBundleIDIsLookedUpBeforeUse(t *testing.T) {
	apps := map[string]string{
		"com.example.app":   `{"data":[{"type":"apps","id":"1009","attributes":{"bundleId":"com.example.app.beta"}},{"type":"apps","id":"1001","attributes":{"bundleId":"com.example.app"}}]}`,
		"com.example.other": `{"data":[{"type":"apps","id":"1002","attributes":{"bundleId":"com.example.other"}}]}`,
	}
	const empty = `{"data":[]}`
	const both = "com.example.app,com.example.other"
	for _, test := range []struct {
		args, app string
		want      asctest.Matcher
		body      string
		extra     []string
	}{
		{"testflight groups list", "", asctest.GET("/v1/apps/1001/betaGroups"), empty, nil},
		{"testflight groups create --name Beta", "", asctest.POST("/v1/betaGroups").JSONBody(`{"data":{"type":"betaGroups","attributes":{"name":"Beta"},"relationships":{"app":{"data":{"type":"apps","id":"1001"}}}}}`), `{"data":{"type":"betaGroups","id":"g1"}}`, nil},
		{"testflight review view", "", asctest.GET("/v1/betaAppReviewDetails", "filter[app]=1001"), empty, nil},
		{"testflight agreements view", "", asctest.GET("/v1/apps/1001/betaLicenseAgreement"), `{"data":{"type":"betaLicenseAgreements","id":"a1"}}`, nil},
		{"testflight agreements list", both, asctest.GET("/v1/betaLicenseAgreements", "filter[app]=1001,1002"), empty, nil},
		{"testflight metrics app-testers", "", asctest.GET("/v1/apps/1001/metrics/betaTesterUsages", "groupBy=betaTesters"), empty, nil},
		{"testflight app-localizations list", "", asctest.GET("/v1/betaAppLocalizations", "filter[app]=1001"), empty, nil},
		{"testflight app-localizations create --locale en-US", "", asctest.POST("/v1/betaAppLocalizations").JSONBody(`{"data":{"type":"betaAppLocalizations","attributes":{"locale":"en-US"},"relationships":{"app":{"data":{"type":"apps","id":"1001"}}}}}`), `{"data":{"type":"betaAppLocalizations","id":"l1"}}`, nil},
		{"testflight pre-release list", "", asctest.GET("/v1/preReleaseVersions", "filter[app]=1001"), empty, nil},
		{"testflight feedback list", "", asctest.GET("/v1/apps/1001/betaFeedbackScreenshotSubmissions"), empty, nil},
		{"testflight testers list", both, asctest.GET("/v1/betaTesters", "filter[apps]=1001,1002"), empty, nil},
		{"testflight testers export", both, asctest.GET("/v1/betaTesters", "filter[apps]=1001,1002", "limit=200"), empty, []string{"--output", filepath.Join(t.TempDir(), "out.csv")}},
		{"testflight testers list", "com.example.app,", asctest.GET("/v1/betaTesters", "filter[apps]=1001"), empty, nil},
		{"testflight agreements list", "", asctest.GET("/v1/betaLicenseAgreements", "filter[app]=1001"), empty, []string{"--next", " "}},
		{"builds uploads list", "", asctest.GET("/v1/apps/1001/buildUploads"), empty, nil},
		{"builds expire-all --keep-latest 1 --confirm", "", asctest.GET("/v1/builds", "filter[app]=1001", "limit=200", "sort=-uploadedDate"), empty, nil},
	} {
		t.Run(test.args, func(t *testing.T) {
			app := cmp.Or(test.app, "com.example.app")
			args := append(strings.Fields(test.args), test.extra...)
			reg := asctest.NewRegistry(t)
			for id := range strings.SplitSeq(strings.TrimSuffix(app, ","), ",") {
				reg.Register(asctest.GET("/v1/apps", "filter[bundleId]="+id, "limit=200"), asctest.JSON(http.StatusOK, apps[id]))
			}
			reg.Register(test.want, asctest.JSON(http.StatusOK, test.body))
			if _, _, err := runRootWithDeps(t, stubClient(t, reg), append(args, "--app", app)...); err != nil {
				t.Fatal(err)
			}

			missing := asctest.NewRegistry(t)
			missing.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.missing", "limit=200"), asctest.JSON(http.StatusOK, apps["com.example.app"]))
			_, _, err := runRootWithDeps(t, stubClient(t, missing), append(args, "--app", "com.example.missing")...)
			if err == nil || !strings.Contains(err.Error(), `no app found for bundle ID "com.example.missing"`) {
				t.Fatalf("error = %v, want the app lookup to fail", err)
			}
		})
	}
}
