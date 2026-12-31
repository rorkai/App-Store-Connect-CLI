package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// A default-only push must not silently omit locales advertised by Apple.
func TestMetadataPushRequiresCompleteLocalizationCollections(t *testing.T) {
	for _, scope := range []struct{ name, dir, collection, resource, field string }{
		{"app-info", "app-info", "/v1/appInfos/appinfo-1/appInfoLocalizations", "appInfoLocalizations", "subtitle"},
		{"version", "version/1.0", "/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "appStoreVersionLocalizations", "keywords"},
	} {
		for _, sample := range []struct {
			name, meta, lastMeta       string
			paginated, duplicate, fail bool
			wantWrites                 int
		}{
			{"missing total", "", "", false, false, false, 1},
			{"complete total", `,"meta":{"paging":{"total":1,"limit":200}}`, "", false, false, false, 1},
			{"missing next", `,"meta":{"paging":{"total":2,"limit":200}}`, "", false, false, true, 0},
			{"complete pagination", `,"meta":{"paging":{"total":2,"limit":200}}`, "", true, false, false, 2},
			{"duplicate page", `,"meta":{"paging":{"total":2,"limit":200}}`, "", true, true, true, 0},
			{"later total", "", `,"meta":{"paging":{"total":3,"limit":200}}`, true, false, true, 0},
		} {
			t.Run(scope.name+"/"+sample.name, func(t *testing.T) {
				dir := t.TempDir()
				target := filepath.Join(dir, scope.dir, "default.json")
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte(fmt.Sprintf(`{%q:"fresh"}`, scope.field)), 0o600); err != nil {
					t.Fatal(err)
				}
				var writes atomic.Int32
				pages := 0
				client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.Method == http.MethodPatch {
						writes.Add(1)
						var body struct {
							Data struct {
								ID         string
								Attributes map[string]string
							}
						}
						if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
							t.Fatal(err)
						}
						if !strings.HasPrefix(req.URL.Path, "/v1/"+scope.resource+"/loc-") || len(body.Data.Attributes) != 1 || body.Data.Attributes[scope.field] != "fresh" {
							t.Fatalf("unexpected mutation %s %+v", req.URL.Path, body)
						}
						return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":%q,"id":%q,"attributes":{"locale":"en-US",%q:"fresh"}}}`, scope.resource, body.Data.ID, scope.field))
					}
					if req.Method != http.MethodGet {
						t.Fatalf("unexpected request %s %s", req.Method, req.URL)
					}
					switch req.URL.Path {
					case "/v1/apps/123456789/appStoreVersions":
						return jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`)
					case "/v1/apps/123456789/appInfos":
						return jsonResponse(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`)
					case strings.Replace(scope.collection, "-1/", "-1/relationships/", 1):
						// The relationship counts more than it lists too, so nothing proves the list complete.
						return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":%q,"id":"loc-en"}],"links":{},"meta":{"paging":{"total":2,"limit":200}}}`, scope.resource))
					case scope.collection:
						pages++
						locale, id, next := "en-US", "loc-en", ""
						if sample.paginated && pages == 1 {
							next = scope.collection + "?cursor=next"
						}
						meta := sample.meta
						if pages == 2 {
							meta = sample.lastMeta
							if !sample.duplicate {
								locale, id = "fr-FR", "loc-fr"
							}
						}
						return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":%q,"id":%q,"attributes":{"locale":%q,%q:"old"}}],"links":{"next":%q}%s}`, scope.resource, id, locale, scope.field, next, meta))
					default:
						t.Fatalf("unexpected request %s", req.URL)
						return nil, nil
					}
				}))
				stdout, stderr, code := runWithDeps(t, client, "metadata", "push", "--app", "123456789", "--version", "1.0", "--dir", dir, "--output", "json")
				if sample.fail {
					if code == 0 || stdout != "" || !strings.Contains(stderr, "incomplete "+scope.name+" localizations: received ") {
						t.Errorf("exit=%d stdout=%s stderr=%s", code, stdout, stderr)
					}
				} else {
					var result struct {
						Applied          bool
						Total, Succeeded int
					}
					if err := json.Unmarshal([]byte(stdout), &result); err != nil {
						t.Fatalf("receipt: %v; stdout=%s stderr=%s", err, stdout, stderr)
					}
					if code != 0 || stderr != "" || !result.Applied || result.Total != sample.wantWrites || result.Succeeded != sample.wantWrites {
						t.Errorf("exit=%d receipt=%+v stderr=%s", code, result, stderr)
					}
				}
				if int(writes.Load()) != sample.wantWrites || pages != map[bool]int{false: 1, true: 2}[sample.paginated] {
					t.Errorf("writes=%d pages=%d", writes.Load(), pages)
				}
			})
		}
	}
}

// A list that holds fewer localizations than App Store Connect counted stops
// push and pull with a request_failed error and a next step.
func TestMetadataIncompleteLocalizationsNameErrorTypeAndNextStep(t *testing.T) {
	for _, command := range []string{"push", "pull"} {
		t.Run(command, func(t *testing.T) {
			dir := t.TempDir()
			writeMetadataScopeFile(t, filepath.Join(dir, "version", "1.0", "en-US.json"), `{"keywords":"fresh"}`)
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.0", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`))
			if command == "pull" {
				reg.Register(asctest.GET("/v1/apps/123456789/appInfos"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`))
				reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
			}
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US","keywords":"old"}}],"links":{},"meta":{"paging":{"total":2,"limit":200}}}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/relationships/appStoreVersionLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en"}],"links":{},"meta":{"paging":{"total":2,"limit":200}}}`))

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "--error-format", "json", "metadata", command, "--app", "123456789", "--version", "1.0", "--dir", dir, "--output", "json")
			if code != cmd.ExitError || stdout != "" || !strings.Contains(stderr, `"type":"request_failed"`) || !strings.Contains(stderr, "run the command again") {
				t.Errorf("exit=%d stdout=%q stderr=%q, want exit 1, no receipt, request_failed and a next step", code, stdout, stderr)
			}
		})
	}
}

// When the list and App Store Connect's count disagree, pull reads the
// relationship: it either names the languages the list left out, which pull
// then reads, or it shows that the count was wrong.
func TestMetadataPullResolvesMiscountedLocalizations(t *testing.T) {
	for _, test := range []struct {
		name, links, wantStderr string
		wantFrench              bool
	}{
		{
			name:       "relationship names only the listed language",
			links:      `{"data":[{"type":"appInfoLocalizations","id":"info-en"}],"links":{},"meta":{"paging":{"total":1,"limit":200}}}`,
			wantStderr: "Warning: App Store Connect counted 2 app-info localizations but holds 1; continuing with those.",
		},
		{
			name:       "relationship names another language",
			links:      `{"data":[{"type":"appInfoLocalizations","id":"info-en"},{"type":"appInfoLocalizations","id":"info-fr"}],"links":{},"meta":{"paging":{"total":2,"limit":200}}}`,
			wantFrench: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.0", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`))
			reg.Register(asctest.GET("/v1/apps/123456789/appInfos"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`))
			reg.Register(asctest.GET("/v1/appInfos/appinfo-1/appInfoLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appInfoLocalizations","id":"info-en","attributes":{"locale":"en-US","name":"App"}}],"links":{},"meta":{"paging":{"total":2,"limit":200}}}`))
			reg.Register(asctest.GET("/v1/appInfos/appinfo-1/relationships/appInfoLocalizations", "limit=200"), asctest.JSON(http.StatusOK, test.links))
			if test.wantFrench {
				reg.Register(asctest.GET("/v1/appInfoLocalizations/info-fr"), asctest.JSON(http.StatusOK, `{"data":{"type":"appInfoLocalizations","id":"info-fr","attributes":{"locale":"fr-FR","name":"Appli"}}}`))
			}
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US","keywords":"old"}}],"links":{},"meta":{"paging":{"total":1,"limit":200}}}`))

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "metadata", "pull", "--app", "123456789", "--version", "1.0", "--dir", dir, "--output", "json")
			if code != 0 || !strings.HasPrefix(stderr, test.wantStderr) || (test.wantStderr == "" && stderr != "") {
				t.Fatalf("exit=%d stdout=%s stderr=%q", code, stdout, stderr)
			}
			if _, err := os.Stat(filepath.Join(dir, "app-info", "en-US.json")); err != nil {
				t.Fatal(err)
			}
			french, err := os.ReadFile(filepath.Join(dir, "app-info", "fr-FR.json"))
			if test.wantFrench != (err == nil) || (test.wantFrench && !strings.Contains(string(french), "Appli")) {
				t.Fatalf("fr-FR.json = %s, err = %v", french, err)
			}
		})
	}
}

// A listed localization without a locale would be missing from the pulled
// files, and a failed recovery read must keep its own error type.
func TestMetadataPullRefusesUnresolvedMiscount(t *testing.T) {
	const links = `{"data":[{"type":"appInfoLocalizations","id":"info-en"}],"links":{},"meta":{"paging":{"total":1,"limit":200}}}`
	for _, test := range []struct {
		name, attributes, links, wantStderr string
		status, wantCode                    int
	}{
		{"listed item without locale", `{"name":"App"}`, links, "incomplete app-info localizations: received 1 of 2", http.StatusOK, cmd.ExitError},
		{"relationship read refused", `{"locale":"en-US","name":"App"}`, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`, "reading the rest failed", http.StatusForbidden, cmd.ExitAuth},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/v1/apps/123456789/appStoreVersions":
					return jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`)
				case "/v1/apps/123456789/appInfos":
					return jsonResponse(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}],"links":{}}`)
				case "/v1/appInfos/appinfo-1/appInfoLocalizations":
					return jsonResponse(http.StatusOK, `{"data":[{"type":"appInfoLocalizations","id":"info-en","attributes":`+test.attributes+`}],"links":{},"meta":{"paging":{"total":2,"limit":200}}}`)
				case "/v1/appInfos/appinfo-1/relationships/appInfoLocalizations":
					return jsonResponse(test.status, test.links)
				default:
					return jsonResponse(http.StatusOK, `{"data":[],"links":{}}`)
				}
			}))
			stdout, stderr, code := runWithDeps(t, client, "metadata", "pull", "--app", "123456789", "--version", "1.0", "--dir", dir, "--output", "json")
			if code != test.wantCode || stdout != "" || !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Fatalf("refused pull wrote files: %v", entries)
			}
		})
	}
}
