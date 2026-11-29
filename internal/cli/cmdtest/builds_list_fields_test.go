package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestBuildsListFieldsPreserveSparsePagesAndIncludedLinkage(t *testing.T) {
	for _, format := range []string{"json", "table", "markdown"} {
		t.Run(format, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_SPINNER_DISABLED", "1")
			reg := asctest.NewRegistry(t)
			reg.Install()
			const nextURL = "https://api.appstoreconnect.apple.com/v1/builds?filter%5Bapp%5D=123&include=preReleaseVersion,buildBetaDetail&fields%5Bbuilds%5D=processingState,preReleaseVersion,buildBetaDetail&limit=200&cursor=next"
			for page := 1; page <= 2; page++ {
				query := []string{"filter[app]=123", "include=preReleaseVersion,buildBetaDetail", "fields[builds]=processingState,preReleaseVersion,buildBetaDetail", "limit=200"}
				next := nextURL
				if page == 2 {
					query = append(query, "cursor=next")
					next = ""
				}
				reg.Register(asctest.GET("/v1/builds", query...), asctest.JSON(http.StatusOK, fmt.Sprintf(`{
					"data":[{"type":"builds","id":"build-%[1]d","attributes":{"processingState":"VALID"},
					"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-%[1]d"}},"buildBetaDetail":{"data":{"type":"buildBetaDetails","id":"detail-%[1]d"}}}}],
					"included":[{"type":"preReleaseVersions","id":"prv-%[1]d","attributes":{"version":"%[1]d.0.0","platform":"IOS"}}],
					"links":{"next":%[2]q}}`, page, next)))
			}
			var exitCode int
			stdout, stderr := captureOutput(t, func() {
				exitCode = rootcmd.Run([]string{"builds", "list", "--app", "123", "--fields", "processingState,processingState", "--include", "buildBetaDetail", "--paginate", "--output", format}, "1.2.3")
			})
			if exitCode != 0 || stderr != "" {
				t.Fatalf("exit=%d, stderr=%q", exitCode, stderr)
			}
			if len(reg.Requests()) != 2 {
				t.Fatalf("requests=%d, want both pages", len(reg.Requests()))
			}
			if format == "json" {
				var envelope struct {
					Data []struct {
						ID         string         `json:"id"`
						Attributes map[string]any `json:"attributes"`
					} `json:"data"`
					Included []json.RawMessage `json:"included"`
				}
				if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
					t.Fatal(err)
				}
				if len(envelope.Data) != 2 || len(envelope.Included) != 2 {
					t.Fatalf("incomplete merged envelope: %s", stdout)
				}
				for i, row := range envelope.Data {
					if row.ID != fmt.Sprintf("build-%d", i+1) || len(row.Attributes) != 1 || row.Attributes["processingState"] != "VALID" {
						t.Fatalf("sparse attributes changed: %+v", row)
					}
				}
			} else {
				for _, want := range []string{"build-1", "build-2", "1.0.0", "2.0.0", "VALID", "Expired"} {
					if !strings.Contains(stdout, want) {
						t.Fatalf("missing %q in %s output: %s", want, format, stdout)
					}
				}
				if strings.Contains(stdout, "false") {
					t.Fatalf("omitted expiry rendered as false: %s", stdout)
				}
			}
		})
	}
}
