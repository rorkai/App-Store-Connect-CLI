package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// TestBundleIDsCreateConflictNamesTheCause pins how bundle-ids create explains
// Apple's 409: it reads the team's bundle IDs and says whether this team
// already holds the identifier, instead of listing every possible cause.
func TestBundleIDsCreateConflictNamesTheCause(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	const conflict = `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"Apple conflict detail."}]}`
	tests := []struct {
		name      string
		list      string
		wantText  string
		wantJSON  string
		notInText string
	}{
		{
			name:      "registered on this team",
			list:      `{"data":[{"type":"bundleIds","id":"BUNDLE1234","attributes":{"identifier":"com.example.app.widget","name":"Widget","platform":"IOS"}},{"type":"bundleIds","id":"BUNDLE5678","attributes":{"identifier":"com.example.app","name":"Example","platform":"IOS"}}],"links":{}}`,
			wantText:  "Hint: This team already registered com.example.app as bundle ID BUNDLE5678; use it instead of creating another (asc bundle-ids view --id BUNDLE5678).\n",
			wantJSON:  "asc bundle-ids list --identifier IDENTIFIER",
			notInText: "another team",
		},
		{
			name:      "not on this team",
			list:      `{"data":[{"type":"bundleIds","id":"BUNDLE1234","attributes":{"identifier":"com.example.app.widget","name":"Widget","platform":"IOS"}}],"links":{}}`,
			wantText:  "Hint: No bundle ID on this team uses this identifier, so another team registered it or Apple refused the --name.",
			wantJSON:  "Choose a different --identifier",
			notInText: "already registered",
		},
		{
			name:      "registered on this team only for another platform",
			list:      `{"data":[{"type":"bundleIds","id":"BUNDLE9999","attributes":{"identifier":"com.example.app","name":"Example","platform":"MAC_OS"}}],"links":{}}`,
			wantText:  "Hint: This team registered com.example.app only for MAC_OS. Inspect it with `asc bundle-ids list --identifier com.example.app` before choosing a different --identifier.\n",
			wantJSON:  "This team registered this identifier only for another platform.",
			notInText: "another team",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			for range 2 {
				reg.Register(asctest.POST("/v1/bundleIds"), asctest.JSON(http.StatusConflict, conflict))
				reg.Register(asctest.GET("/v1/bundleIds", "filter[identifier]=com.example.app", "limit=200"), asctest.JSON(http.StatusOK, test.list))
			}
			args := []string{"bundle-ids", "create", "--identifier", "com.example.app", "--name", "Example", "--output", "json"}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), args...)
			if code != cmd.ExitConflict || stdout != "" || !strings.Contains(stderr, test.wantText) || strings.Contains(stderr, test.notInText) {
				t.Fatalf("exit code = %d, stdout = %q, stderr = %q, want %q", code, stdout, stderr, test.wantText)
			}

			stdout, stderr, code = runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, args...)...)
			checkCatalogCommandHint(t, stdout, stderr, code, http.StatusConflict, test.wantJSON, []string{"com.example.app", "BUNDLE5678"})
		})
	}
}
