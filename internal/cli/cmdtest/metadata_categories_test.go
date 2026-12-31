package cmdtest

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// metadataCategoriesHTTP serves version and app-info resolution plus category
// relationships from remote, and records each PATCH body. When storeOnPatch is
// true, a PATCH updates remote with the submitted relationships.
func metadataCategoriesHTTP(t *testing.T, remote map[string]string, storeOnPatch bool, patches *[]map[string]string) {
	t.Helper()
	withMetadataReviewHTTP(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/v1/apps/100000001/appInfos":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`), nil
		case req.URL.Path == "/v1/apps/100000001/appStoreVersions":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`), nil
		case req.URL.Path == "/v1/appInfos/appinfo-1" && req.Method == http.MethodGet:
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"appInfos","id":"appinfo-1"}}`), nil
		case req.URL.Path == "/v1/appInfos/appinfo-1" && req.Method == http.MethodPatch:
			var payload struct {
				Data struct {
					Relationships map[string]struct {
						Data struct {
							ID string `json:"id"`
						} `json:"data"`
					} `json:"relationships"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode PATCH payload: %v", err)
			}
			submitted := map[string]string{}
			for name, relationship := range payload.Data.Relationships {
				submitted[name] = relationship.Data.ID
				if storeOnPatch {
					remote[name] = relationship.Data.ID
				}
			}
			*patches = append(*patches, submitted)
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"appInfos","id":"appinfo-1"}}`), nil
		case strings.HasPrefix(req.URL.Path, "/v1/appInfos/appinfo-1/relationships/") && req.Method == http.MethodGet:
			name := strings.TrimPrefix(req.URL.Path, "/v1/appInfos/appinfo-1/relationships/")
			if id := remote[name]; id != "" {
				return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"appCategories","id":"`+id+`"}}`), nil
			}
			if name == "secondaryCategory" {
				return jsonHTTPResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`), nil
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":null}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
}

func TestMetadataCategoriesPullPlanApproveApply(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	remote := map[string]string{"primaryCategory": "GAMES", "primarySubcategoryOne": "GAMES_ACTION"}
	var patches []map[string]string
	metadataCategoriesHTTP(t, remote, true, &patches)

	dir := t.TempDir()
	reviewDir := filepath.Join(t.TempDir(), "review")
	common := []string{"--app", "100000001", "--version", "1.2.3", "--dir", dir, "--include", "categories", "--output", "json"}

	runMetadataReviewCommand(t, append([]string{"metadata", "pull"}, common...))
	pulled, err := os.ReadFile(filepath.Join(dir, "categories.json"))
	if err != nil {
		t.Fatalf("read pulled categories: %v", err)
	}
	var pulledValues map[string]string
	if err := json.Unmarshal(pulled, &pulledValues); err != nil {
		t.Fatalf("parse pulled categories: %v\n%s", err, pulled)
	}
	if len(pulledValues) != 2 || pulledValues["primaryCategory"] != "GAMES" || pulledValues["primarySubcategoryOne"] != "GAMES_ACTION" {
		t.Fatalf("pulled categories = %v", pulledValues)
	}

	edited := "\ufeff" + `{"primaryCategory":"GAMES","primarySubcategoryOne":"GAMES_PUZZLE","secondaryCategory":"ENTERTAINMENT"}`
	if err := os.WriteFile(filepath.Join(dir, "categories.json"), []byte(edited), 0o644); err != nil {
		t.Fatalf("write categories: %v", err)
	}

	planStdout := runMetadataReviewCommand(t, append([]string{"metadata", "plan", "--review-dir", reviewDir}, common...))
	var planOut struct {
		Plan struct {
			Adds    []map[string]string `json:"adds"`
			Updates []map[string]string `json:"updates"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(planStdout), &planOut); err != nil {
		t.Fatalf("parse plan: %v\n%s", err, planStdout)
	}
	if len(planOut.Plan.Adds) != 1 || planOut.Plan.Adds[0]["key"] != "categories:secondaryCategory" || planOut.Plan.Adds[0]["to"] != "ENTERTAINMENT" {
		t.Fatalf("plan adds = %v", planOut.Plan.Adds)
	}
	if len(planOut.Plan.Updates) != 1 || planOut.Plan.Updates[0]["key"] != "categories:primarySubcategoryOne" ||
		planOut.Plan.Updates[0]["from"] != "GAMES_ACTION" || planOut.Plan.Updates[0]["to"] != "GAMES_PUZZLE" {
		t.Fatalf("plan updates = %v", planOut.Plan.Updates)
	}
	if len(patches) != 0 {
		t.Fatalf("plan must not mutate, patches=%v", patches)
	}

	runMetadataReviewCommand(t, []string{"metadata", "approve", "--review-dir", reviewDir, "--scope", "categories", "--output", "json"})

	applyStdout := runMetadataReviewCommand(t, append([]string{"metadata", "apply", "--review-dir", reviewDir, "--confirm"}, common...))
	var applyOut struct {
		Applied bool `json:"applied"`
		Actions []struct {
			Scope  string `json:"scope"`
			Status string `json:"status"`
		} `json:"actions"`
	}
	if err := json.Unmarshal([]byte(applyStdout), &applyOut); err != nil {
		t.Fatalf("parse apply: %v\n%s", err, applyStdout)
	}
	if !applyOut.Applied || len(applyOut.Actions) != 1 || applyOut.Actions[0].Scope != "categories" || applyOut.Actions[0].Status != "succeeded" {
		t.Fatalf("apply output = %s", applyStdout)
	}
	if len(patches) != 1 || len(patches[0]) != 2 || patches[0]["primarySubcategoryOne"] != "GAMES_PUZZLE" || patches[0]["secondaryCategory"] != "ENTERTAINMENT" {
		t.Fatalf("PATCH relationships = %v, want only the changed categories", patches)
	}
}

func TestMetadataCategoriesPullPreservesFileWhenAppInfoIsMissing(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	dir := t.TempDir()
	path := filepath.Join(dir, "categories.json")
	original := `{"primaryCategory":"GAMES"}`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/100000001/appStoreVersions", "filter[versionString]=1.2.3", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`))
	notFound := asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`)
	reg.Register(asctest.GET("/v1/appInfos/missing-app-info", "include=app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appInfos","id":"missing-app-info","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`))
	for _, relationship := range []string{"primaryCategory", "primarySubcategoryOne", "primarySubcategoryTwo", "secondaryCategory", "secondarySubcategoryOne", "secondarySubcategoryTwo"} {
		reg.Register(asctest.GET("/v1/appInfos/missing-app-info/relationships/"+relationship), notFound)
	}
	reg.Register(asctest.GET("/v1/appInfos/missing-app-info"), notFound)

	stdout, stderr, runErr := runRootCommand(t, []string{
		"metadata", "pull", "--app", "100000001", "--app-info", "missing-app-info", "--version", "1.2.3",
		"--dir", dir, "--include", "categories", "--force", "--output", "json",
	})
	if !asc.IsNotFound(runErr) || stdout != "" || !strings.Contains(runErr.Error(), "metadata pull: read categories:") {
		t.Fatalf("expected category read error without success output, got err=%v stdout=%q stderr=%q", runErr, stdout, stderr)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != original {
		t.Fatalf("failed pull changed categories from %q to %q", original, contents)
	}
}

func TestMetadataCategoriesApplyFailsWhenReadBackDiffers(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Chdir(t.TempDir())

	var patches []map[string]string
	metadataCategoriesHTTP(t, map[string]string{"primaryCategory": "GAMES"}, false, &patches)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "categories.json"), []byte(`{"primaryCategory":"UTILITIES"}`), 0o644); err != nil {
		t.Fatalf("write categories: %v", err)
	}

	stdout, stderr, runErr := runRootCommand(t, []string{
		"metadata", "apply", "--app", "100000001", "--version", "1.2.3", "--dir", dir, "--include", "categories", "--output", "json",
	})
	if runErr == nil || !strings.HasPrefix(runErr.Error(), "metadata apply: categories update failed: read back differs: primaryCategory=") {
		t.Fatalf("err = %v, want the categories update failure summary\nstdout=%s", runErr, stdout)
	}
	if len(patches) == 0 {
		t.Fatal("expected a categories PATCH")
	}
	var out struct {
		Applied bool `json:"applied"`
		Failed  int  `json:"failed"`
		Actions []struct {
			Error string `json:"error"`
		} `json:"actions"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("parse apply: %v\n%s", err, stdout)
	}
	if out.Applied || out.Failed != 1 || len(out.Actions) != 1 || !strings.Contains(out.Actions[0].Error, `primaryCategory="GAMES" (want "UTILITIES")`) {
		t.Fatalf("apply output = %s\nstderr=%s", stdout, stderr)
	}
}

func TestMetadataCategoriesRejectsInvalidCanonicalFile(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	tests := []struct {
		name       string
		body       string
		wantErr    string
		missingDir bool
		include    string
	}{
		{name: "missing file", wantErr: "--include categories requires"},
		{name: "missing --dir", missingDir: true, wantErr: "--dir does not exist: "},
		{name: "missing --dir with localizations only", missingDir: true, include: "localizations", wantErr: "--dir does not exist: "},
		{name: "unknown field", body: `{"tertiaryCategory":"GAMES"}`, wantErr: `unknown field "tertiaryCategory"; categories fields: primaryCategory, primarySubcategoryOne, primarySubcategoryTwo, secondaryCategory, secondarySubcategoryOne, secondarySubcategoryTwo`},
		{name: "null clears are unsupported", body: `{"secondaryCategory":null}`, wantErr: "secondaryCategory cannot be null"},
		{name: "every invalid field in key order", body: `{"tertiaryCategory":"GAMES","secondaryCategory":null,"primaryCategory":1,"alpha":"x"}`, wantErr: `unknown fields "alpha", "tertiaryCategory"; categories fields: primaryCategory, primarySubcategoryOne, primarySubcategoryTwo, secondaryCategory, secondarySubcategoryOne, secondarySubcategoryTwo; primaryCategory must be a string; secondaryCategory cannot be null; omit it to leave the value unchanged`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if test.missingDir {
				dir = filepath.Join(dir, "missing", "nested")
			}
			if test.body != "" {
				if err := os.WriteFile(filepath.Join(dir, "categories.json"), []byte(test.body), 0o644); err != nil {
					t.Fatalf("write categories: %v", err)
				}
			}
			asctest.NewRegistry(t).Install()
			stdout, stderr, runErr := runRootCommand(t, []string{
				"metadata", "plan", "--app", "100000001", "--version", "1.2.3", "--dir", dir, "--include", cmp.Or(test.include, "categories"),
				"--review-dir", filepath.Join(t.TempDir(), "review"),
			})
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected usage error, got %v", runErr)
			}
			if stdout != "" || !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("stdout=%q stderr=%q, want %q", stdout, stderr, test.wantErr)
			}
		})
	}
}

func TestMetadataCategoriesPushNamesTheRejectedCategoryFix(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Chdir(t.TempDir())

	tests := []struct {
		name     string
		body     string
		remote   map[string]string
		parents  map[string]string
		wantHint string
	}{
		{
			name:     "subcategory as secondary category",
			body:     `{"primaryCategory":"GAMES","secondaryCategory":"GAMES_SPORTS"}`,
			parents:  map[string]string{"GAMES_SPORTS": "GAMES"},
			wantHint: "GAMES_SPORTS is a subcategory of GAMES; set primaryCategory to GAMES and primarySubcategoryOne to GAMES_SPORTS.",
		},
		{
			name:     "subcategory of the unchanged primary as secondary category",
			body:     `{"primaryCategory":"GAMES","secondaryCategory":"GAMES_SPORTS"}`,
			remote:   map[string]string{"primaryCategory": "GAMES"},
			parents:  map[string]string{"GAMES_SPORTS": "GAMES"},
			wantHint: "GAMES_SPORTS is a subcategory of GAMES; set primaryCategory to GAMES and primarySubcategoryOne to GAMES_SPORTS.",
		},
		{
			name:     "unknown category ID",
			body:     `{"primaryCategory":"SPORT"}`,
			wantHint: "App Store Connect rejected a category ID in categories.json. Use an ID from asc categories list for primaryCategory and secondaryCategory, and an ID from asc categories subcategories --category-id CATEGORY_ID for that category's subcategory fields.",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			withMetadataReviewHTTP(t, func(req *http.Request) (*http.Response, error) {
				switch {
				case req.URL.Path == "/v1/apps/100000001/appInfos":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appInfos","id":"appinfo-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`), nil
				case req.URL.Path == "/v1/apps/100000001/appStoreVersions":
					return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`), nil
				case strings.HasPrefix(req.URL.Path, "/v1/appInfos/appinfo-1/relationships/"):
					if id := test.remote[strings.TrimPrefix(req.URL.Path, "/v1/appInfos/appinfo-1/relationships/")]; id != "" {
						return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"appCategories","id":"`+id+`"}}`), nil
					}
					return jsonHTTPResponse(http.StatusOK, `{"data":null}`), nil
				case req.URL.Path == "/v1/appInfos/appinfo-1" && req.Method == http.MethodPatch:
					return jsonHTTPResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"The relationship is not valid for this request.","source":{"pointer":"/data/relationships/secondaryCategory"}}]}`), nil
				case strings.HasPrefix(req.URL.Path, "/v1/appCategories/") && strings.HasSuffix(req.URL.Path, "/parent"):
					id := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/appCategories/"), "/parent")
					if parent := test.parents[id]; parent != "" {
						return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"appCategories","id":"`+parent+`"}}`), nil
					}
					return jsonHTTPResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`), nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, nil
				}
			})
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "categories.json"), []byte(test.body), 0o644); err != nil {
				t.Fatalf("write categories: %v", err)
			}

			_, _, runErr := runRootCommand(t, []string{
				"metadata", "push", "--app", "100000001", "--version", "1.2.3", "--dir", dir, "--include", "categories", "--output", "json",
			})
			hinted, ok := errors.AsType[*shared.HintedError](runErr)
			if !ok || hinted.Hint != test.wantHint {
				t.Fatalf("hint = %+v (err %v), want %q", hinted, runErr, test.wantHint)
			}
		})
	}
}
