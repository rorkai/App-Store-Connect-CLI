package cmdtest

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Replacing a header uses DELETE before reservation; --confirm alone must not
// bypass the deletion authorization offered by metadata push/apply.
func TestMetadataHeaderReplacementRequiresAllowDeletes(t *testing.T) {
	for _, tc := range []struct {
		command              string
		allowDeletes, dryRun bool
	}{{"push", false, false}, {"apply", false, false}, {"push", true, false}, {"push", false, true}} {
		t.Run(fmt.Sprintf("%s/deletes=%t/dry=%t", tc.command, tc.allowDeletes, tc.dryRun), func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			t.Chdir(t.TempDir())
			root := t.TempDir()
			dir := filepath.Join(root, "en-US", "app_clip")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			writePNGForMigrate(t, filepath.Join(dir, "header_image.png"), 1800, 1200)
			info, err := os.Stat(filepath.Join(dir, "header_image.png"))
			if err != nil {
				t.Fatal(err)
			}
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[versionString]=1.0", "limit=200"),
				asctest.JSON(200, `{"data":[{"type":"appStoreVersions","id":"VERSION_ID","attributes":{"versionString":"1.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`))
			registerHeaderReads := func() {
				reg.Register(asctest.GET("/v1/appStoreVersions/VERSION_ID/appClipDefaultExperience"),
					asctest.JSON(200, `{"data":{"type":"appClipDefaultExperiences","id":"EXP","attributes":{"action":"OPEN"}}}`))
				reg.Register(asctest.GET("/v1/appClipDefaultExperiences/EXP/appClipDefaultExperienceLocalizations"),
					asctest.JSON(200, `{"data":[{"type":"appClipDefaultExperienceLocalizations","id":"LOC","attributes":{"locale":"en-US"}}]}`))
				reg.Register(asctest.GET("/v1/appClipDefaultExperienceLocalizations/LOC/appClipHeaderImage"),
					asctest.JSON(200, `{"data":{"type":"appClipHeaderImages","id":"OLD_HEADER","attributes":{"sourceFileChecksum":"old"}}}`))
			}
			registerHeaderReads()
			if tc.allowDeletes && !tc.dryRun {
				registerHeaderReads()
				reg.Register(asctest.DELETE("/v1/appClipHeaderImages/OLD_HEADER"), asctest.JSON(204, ``))
				reg.Register(asctest.POST("/v1/appClipHeaderImages").JSONBody(fmt.Sprintf(`{"data":{"type":"appClipHeaderImages","attributes":{"fileSize":%d,"fileName":"header_image.png"},"relationships":{"appClipDefaultExperienceLocalization":{"data":{"type":"appClipDefaultExperienceLocalizations","id":"LOC"}}}}}`, info.Size())),
					asctest.JSON(400, `{"errors":[{"status":"400","code":"INVALID","title":"reservation rejected"}]}`))
			}
			args := []string{"metadata", tc.command, "--app", "123456789", "--version", "1.0", "--dir", root, "--include", "app-clip", "--output", "json"}
			if tc.dryRun {
				args = append(args, "--dry-run")
			} else {
				args = append(args, "--confirm")
			}
			if tc.allowDeletes {
				args = append(args, "--allow-deletes")
			}
			var runErr error
			stdout, _ := captureOutput(t, func() { runErr = RootCommand("test").ParseAndRun(context.Background(), args) })
			var mutations []string
			for _, req := range reg.Requests() {
				if req.Method != http.MethodGet {
					mutations = append(mutations, req.Method+" "+req.URL.Path)
				}
			}
			if tc.dryRun {
				if runErr != nil {
					t.Fatal(runErr)
				}
				if len(mutations) > 0 {
					t.Fatalf("dry-run mutated: %v", mutations)
				}
				var plan struct {
					Deletes []struct {
						Scope  string `json:"scope"`
						Reason string `json:"reason"`
						From   string `json:"from"`
					} `json:"deletes"`
				}
				if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
					t.Fatal(err)
				}
				if len(plan.Deletes) != 1 || plan.Deletes[0].Scope != "store-assets" || plan.Deletes[0].Reason != "replace" || !strings.Contains(plan.Deletes[0].From, "OLD_HEADER") {
					t.Fatalf("dry-run concealed replacement deletion: %s", stdout)
				}
				return
			}
			if !tc.allowDeletes {
				if runErr == nil || !strings.Contains(runErr.Error(), "--allow-deletes") {
					t.Errorf("expected deletion authorization error, got %v", runErr)
				}
				if len(mutations) != 0 {
					t.Errorf("mutated without deletion authorization: %v", mutations)
				}
				return
			}
			if runErr == nil {
				t.Fatal("expected reservation failure")
			}
			if len(mutations) != 2 || mutations[0] != "DELETE /v1/appClipHeaderImages/OLD_HEADER" || mutations[1] != "POST /v1/appClipHeaderImages" {
				t.Fatalf("authorized replacement mutations=%v", mutations)
			}
			var receipt struct {
				AssetResults []struct {
					PreviousID      string `json:"previousId"`
					PreviousDeleted bool   `json:"previousDeleted"`
					Status          string `json:"status"`
				} `json:"assetResults"`
			}
			if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
				t.Fatalf("decode partial receipt: %v; %s", err, stdout)
			}
			if len(receipt.AssetResults) != 1 || receipt.AssetResults[0].PreviousID != "OLD_HEADER" || !receipt.AssetResults[0].PreviousDeleted || receipt.AssetResults[0].Status != "failed" {
				t.Fatalf("missing authorized replacement receipt: %s", stdout)
			}
		})
	}
}

// Catches a header image that cannot be used being deleted for, or skipped as,
// a good one.
func TestMetadataHeaderUnusableImageIsRejectedBeforeWrites(t *testing.T) {
	for _, tc := range []struct {
		name      string
		truncated bool
		remote    string
		want      string
	}{
		{name: "local file cut off", truncated: true, remote: `"sourceFileChecksum":"old"`, want: "is not a decodable image"},
		{name: "remote delivery failed", remote: `"sourceFileChecksum":%q,"assetDeliveryState":{"state":"FAILED","errors":[{"code":"IMAGE_INCORRECT_DIMENSIONS"}]}`, want: "asc app-clips header-images delete --id \"HEADER\" --confirm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			t.Chdir(t.TempDir())
			root := t.TempDir()
			dir := filepath.Join(root, "en-US", "app_clip")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "header_image.png")
			writePNGForMigrate(t, path, 1800, 1200)
			if tc.truncated {
				if err := os.Truncate(path, 33); err != nil {
					t.Fatal(err)
				}
			} else {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				tc.remote = fmt.Sprintf(tc.remote, fmt.Sprintf("%x", md5.Sum(data)))
			}
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/apps/123456789/appStoreVersions":
					return statusJSONResponse(`{"data":[{"type":"appStoreVersions","id":"VERSION_ID","attributes":{"versionString":"1.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`), nil
				case "GET /v1/appStoreVersions/VERSION_ID/appClipDefaultExperience":
					return statusJSONResponse(`{"data":{"type":"appClipDefaultExperiences","id":"EXP","attributes":{"action":"OPEN"}}}`), nil
				case "GET /v1/appClipDefaultExperiences/EXP/appClipDefaultExperienceLocalizations":
					return statusJSONResponse(`{"data":[{"type":"appClipDefaultExperienceLocalizations","id":"LOC","attributes":{"locale":"en-US"}}]}`), nil
				case "GET /v1/appClipDefaultExperienceLocalizations/LOC/appClipHeaderImage":
					return statusJSONResponse(`{"data":{"type":"appClipHeaderImages","id":"HEADER","attributes":{` + tc.remote + `}}}`), nil
				}
				t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				return nil, errors.New("unexpected request")
			})
			installDefaultTransport(t, transport)
			_, _, err := runRootWithDeps(t, stubClient(t, transport),
				"metadata", "push", "--app", "123456789", "--version", "1.0", "--dir", root, "--include", "app-clip", "--allow-deletes", "--confirm", "--output", "json")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}
